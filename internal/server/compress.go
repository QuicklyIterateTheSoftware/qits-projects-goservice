package server

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

// The answers of the API operations are gzipped for a caller that accepts it
// (qits-5108): a project's work list is megabytes of JSON, held in memory
// until a slow caller has read it all.

// minCompressed is the smallest body that is compressed; a smaller one goes
// as it is.
const minCompressed = 8 << 10

// writesItsOwnAnswer are the operations whose handler writes the response
// itself rather than answer through apicall: event streams, the desk's
// prompts and answers, and file contents. They are never wrapped, so their
// writer is the server's own, with its Flusher and Hijacker.
// TestOnlyAnswersAreCompressed keeps this list the generated one.
var writesItsOwnAnswer = map[string]bool{
	apigen.OpGetAgentLastAnswer.ID:                   true,
	apigen.OpPromptAgent.ID:                          true,
	apigen.OpStreamProjectEvents.ID:                  true,
	apigen.OpStreamLive.ID:                           true,
	apigen.OpGetFrontDeskLastAnswer.ID:               true,
	apigen.OpPromptFrontDesk.ID:                      true,
	apigen.OpStreamRefinementEvents.ID:               true,
	apigen.OpGetRefinementPromptAttachmentContent.ID: true,
	apigen.OpGetWorkDossierAssetContent.ID:           true,
	apigen.OpGetWorkAttachmentContent.ID:             true,
	apigen.OpGetImageContent.ID:                      true,
}

var gzipWriters = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed) // a valid level: no error
	return z
}}

// compressJSON gzips next's answer when the caller accepts gzip, the answer
// is JSON (application/json or +json, with no Content-Encoding of its own) and
// its body is at least minCompressed bytes. Every other answer passes as it
// is.
func compressJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !acceptsGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{ResponseWriter: w}
		completed := false
		defer func() {
			if completed {
				cw.finish()
			} else { // a panic: what was held is not sent as if it were whole
				cw.release()
			}
		}()
		next.ServeHTTP(cw, r)
		completed = true
	})
}

// acceptsGzip is whether an Accept-Encoding allows gzip: named with a q above
// zero, or * with one and gzip not named.
func acceptsGzip(values []string) bool {
	star := false
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			name, params, _ := strings.Cut(part, ";")
			name = strings.ToLower(strings.TrimSpace(name))
			if name != "gzip" && name != "*" {
				continue
			}
			ok := true
			for _, p := range strings.Split(params, ";") {
				k, val, found := strings.Cut(strings.TrimSpace(p), "=")
				if found && strings.EqualFold(strings.TrimSpace(k), "q") {
					q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
					ok = err == nil && q > 0
				}
			}
			if name == "gzip" {
				return ok
			}
			star = star || ok
		}
	}
	return star
}

func isJSON(contentType string) bool {
	if contentType == "" {
		return false
	}
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && (media == "application/json" || strings.HasSuffix(media, "+json"))
}

// compressWriter holds the status of an answer that may be compressed until
// its body shows whether it is large enough.
type compressWriter struct {
	http.ResponseWriter
	status  int    // the status held
	held    bool   // a status is held
	decided bool   // the status went out: z says whether compressed
	buf     []byte // the body so far, while held
	z       *gzip.Writer
}

func (c *compressWriter) WriteHeader(code int) {
	switch {
	case c.decided:
		c.ResponseWriter.WriteHeader(code) // net/http says it is superfluous
	case c.held:
	case code < 200: // informational: goes now, the answer follows
		c.ResponseWriter.WriteHeader(code)
	case c.candidate(code):
		c.status, c.held = code, true
	default:
		c.decided = true
		c.ResponseWriter.WriteHeader(code)
	}
}

// candidate is whether an answer with code and the headers set so far may be
// compressed.
func (c *compressWriter) candidate(code int) bool {
	h := c.Header()
	if code == http.StatusNoContent || code == http.StatusNotModified || h.Get("Content-Encoding") != "" || !isJSON(h.Get("Content-Type")) {
		return false
	}
	if cl := h.Get("Content-Length"); cl != "" {
		n, err := strconv.ParseInt(cl, 10, 64)
		return err == nil && n >= minCompressed
	}
	return true
}

func (c *compressWriter) Write(p []byte) (int, error) {
	if !c.held && !c.decided {
		c.WriteHeader(http.StatusOK)
	}
	switch {
	case c.z != nil:
		return c.z.Write(p)
	case c.decided:
		return c.ResponseWriter.Write(p)
	case len(c.buf)+len(p) < minCompressed:
		c.buf = append(c.buf, p...)
		return len(p), nil
	}
	if err := c.compress(); err != nil {
		return 0, err
	}
	return c.z.Write(p)
}

// compress sends the held status as a gzipped answer, and what was held of
// the body into the compressor.
func (c *compressWriter) compress() error {
	h := c.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	c.decided = true
	c.ResponseWriter.WriteHeader(c.status)
	c.z = gzipWriters.Get().(*gzip.Writer)
	c.z.Reset(c.ResponseWriter)
	held := c.buf
	c.buf = nil
	if len(held) > 0 {
		if _, err := c.z.Write(held); err != nil {
			return err
		}
	}
	return nil
}

// passOn sends the held status and body as they are.
func (c *compressWriter) passOn() error {
	c.decided = true
	c.ResponseWriter.WriteHeader(c.status)
	held := c.buf
	c.buf = nil
	if len(held) > 0 {
		_, err := c.ResponseWriter.Write(held)
		return err
	}
	return nil
}

// finish ends the answer once the handler returned.
func (c *compressWriter) finish() {
	switch {
	case c.z != nil:
		_ = c.z.Close()
		c.release()
	case c.held && !c.decided:
		_ = c.passOn()
	}
}

// release gives the compressor back.
func (c *compressWriter) release() {
	if c.z != nil {
		c.z.Reset(io.Discard)
		gzipWriters.Put(c.z)
		c.z = nil
	}
}

// Flush sends what is held: a body flushed before it reached minCompressed
// goes uncompressed.
func (c *compressWriter) Flush() {
	switch {
	case c.z != nil:
		_ = c.z.Flush()
	case c.held && !c.decided:
		_ = c.passOn()
	}
	_ = http.NewResponseController(c.ResponseWriter).Flush()
}

// Hijack hands over the connection while nothing of the answer was written.
func (c *compressWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if c.held || c.decided {
		return nil, nil, errors.New("server: the answer has begun; the connection cannot be hijacked")
	}
	return http.NewResponseController(c.ResponseWriter).Hijack()
}

// Unwrap is the writer underneath, for http.ResponseController.
func (c *compressWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
