package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every operation whose generated handler writes its own response, and only
// those, is left out of compressJSON.
func TestOnlyAnswersAreCompressed(t *testing.T) {
	files, err := filepath.Glob("../apigen/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	raw := regexp.MustCompile(`gate\(Op(\w+), http\.HandlerFunc\(`)
	generated := map[string]bool{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range raw.FindAllStringSubmatch(string(src), -1) {
			generated[strings.ToLower(m[1][:1])+m[1][1:]] = true
		}
	}
	for id := range generated {
		if !writesItsOwnAnswer[id] {
			t.Errorf("%s writes its own response and would be wrapped", id)
		}
	}
	for id := range writesItsOwnAnswer {
		if !generated[id] {
			t.Errorf("%s answers through apicall and is never compressed", id)
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for in, want := range map[string]bool{
		"": false, "gzip": true, "GZIP": true, "gzip, deflate, br": true, "br;q=1, gzip;q=0.5": true, "gzip;q=0": false, "gzip; q=0.0": false,
		"deflate": false, "*": true, "*;q=0": false, "gzip;q=0, *": false, "identity": false, "x-gzip": false,
	} {
		if got := acceptsGzip([]string{in}); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}

// do serves one request through compressJSON(h), asking gzip with
// acceptEncoding, and answers the response with its body as sent.
func do(t *testing.T, h http.HandlerFunc, acceptEncoding string) (*http.Response, []byte) {
	t.Helper()
	srv := httptest.NewServer(compressJSON(h))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	res, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCompressJSON(t *testing.T) {
	big := []byte(`{"entities":[` + strings.Repeat(`{"title":"a work item"},`, 1000) + `{}]}` + "\n")
	small := big[:minCompressed-1]
	answer := func(contentType string, status int, chunks ...[]byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			if contentType != "" {
				w.Header().Set("Content-Type", contentType)
			}
			w.WriteHeader(status)
			for _, c := range chunks {
				_, _ = w.Write(c)
			}
		}
	}
	split := func(b []byte, n int) [][]byte {
		var out [][]byte
		for len(b) > n {
			out = append(out, b[:n])
			b = b[n:]
		}
		return append(out, b)
	}
	for _, c := range []struct {
		name, accept string
		h            http.HandlerFunc
		body         []byte
		compressed   bool
	}{
		{"a large answer", "gzip", answer("application/json", 200, big), big, true},
		{"a large answer in small writes", "gzip, br", answer("application/json", 200, split(big, 100)...), big, true},
		{"a large refusal", "gzip", answer("application/problem+json; charset=utf-8", 400, big), big, true},
		{"a large answer with its length", "gzip", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			answer("application/json", 200, big)(w, nil)
		}, big, true},
		{"an answer below the threshold", "gzip", answer("application/json", 200, small), small, false},
		{"an answer below the threshold in small writes", "gzip", answer("application/json", 200, split(small, 100)...), small, false},
		{"a caller that does not accept gzip", "", answer("application/json", 200, big), big, false},
		{"a caller that refuses gzip", "gzip;q=0", answer("application/json", 200, big), big, false},
		{"text", "gzip", answer("text/plain", 200, big), big, false},
		{"no content type", "gzip", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(big) }, big, false},
		{"an encoded answer", "gzip", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "br")
			answer("application/json", 200, big)(w, nil)
		}, big, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, body := do(t, c.h, c.accept)
			if got := res.Header.Get("Content-Encoding") == "gzip"; got != c.compressed {
				t.Fatalf("compressed: %v, headers %v", got, res.Header)
			}
			if c.compressed {
				if res.Header.Get("Vary") != "Accept-Encoding" || res.ContentLength != -1 && res.ContentLength != int64(len(body)) { // the compressed length, if any
					t.Errorf("headers %v, length %d", res.Header, res.ContentLength)
				}
				if len(body) >= len(c.body) {
					t.Errorf("%d bytes compressed to %d", len(c.body), len(body))
				}
				body = gunzip(t, body)
			} else if res.Header.Get("Vary") != "" {
				t.Errorf("Vary on an uncompressed answer: %v", res.Header)
			}
			if !bytes.Equal(body, c.body) {
				t.Errorf("body differs: %d bytes, want %d", len(body), len(c.body))
			}
		})
	}
}

// A writer that flushes before the threshold streams uncompressed, and a
// handler that hijacks still can.
func TestCompressJSONKeepsFlushAndHijack(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(compressJSON(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hijack" {
			conn, rw, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
			_ = rw.Flush()
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"first\":true}\n"))
		w.(http.Flusher).Flush()
		<-release
	})))
	defer srv.Close()
	defer close(release)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}, Timeout: 10 * time.Second}
	req, _ := http.NewRequest("GET", srv.URL+"/hijack", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(res.Body); string(b) != "ok" {
		t.Errorf("hijacked: %q", b)
	}
	res.Body.Close()

	req, _ = http.NewRequest("GET", srv.URL+"/flush", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "{\"first\":true}\n" || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("%q %v %v", line, err, res.Header)
	}
}
