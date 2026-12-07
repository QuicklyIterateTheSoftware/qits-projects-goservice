package hints_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
)

func TestTopicOf(t *testing.T) {
	if hints.TopicOf("TICKET") != hints.Tickets || hints.TopicOf("EPIC") != hints.Epics {
		t.Fatal("topic")
	}
}

func TestStreamDebouncesAndBeats(t *testing.T) {
	hub := &hints.Hub{Debounce: 50 * time.Millisecond, Heartbeat: 300 * time.Millisecond}
	var nilHub *hints.Hub
	nilHub.Hint("p", "epics") // a nil hub drops hints
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hub.Stream(w, r, "p") }))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	rd := bufio.NewReader(res.Body)
	next := func() string {
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line != "\n" {
				return line
			}
		}
	}
	hub.Hint("", "epics")    // no project: dropped
	hub.Hint("q", "epics")   // nobody watches q
	hub.Hint("p", "epics")   // at once
	hub.Hint("p", "epics")   // the trailing one
	hub.Hint("p", "epics")   // folded into it
	hub.Hint("p", "tickets") // another topic, at once
	got := []string{next(), next(), next()}
	want := map[string]int{"data:epics\n": 2, "data:tickets\n": 1}
	for _, g := range got {
		want[g]--
	}
	for k, v := range want {
		if v != 0 {
			t.Fatalf("%s off by %d: %v", k, v, got)
		}
	}
	if beat := next(); beat != "data:ping\n" {
		t.Fatalf("heartbeat: %q", beat)
	}
}

func TestDefaults(t *testing.T) {
	hub := &hints.Hub{}
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest("GET", "/", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() { hub.Stream(httptest.NewRecorder(), r, "p"); close(done) }()
	time.Sleep(20 * time.Millisecond)
	hub.Hint("p", "epics")
	hub.Hint("p", "epics")
	time.Sleep(1100 * time.Millisecond) // the default window closes and sends the trailing hint
	cancel()
	<-done
}

type broken struct{ http.ResponseWriter }

func (broken) Write([]byte) (int, error) { return 0, http.ErrHandlerTimeout }

func TestStreamStopsOnAFailedWrite(t *testing.T) {
	hub := &hints.Hub{Heartbeat: 10 * time.Millisecond}
	done := make(chan struct{})
	go func() {
		hub.Stream(broken{httptest.NewRecorder()}, httptest.NewRequest("GET", "/", nil), "p")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream did not stop")
	}
	hub2 := &hints.Hub{}
	done = make(chan struct{})
	go func() {
		hub2.Stream(broken{httptest.NewRecorder()}, httptest.NewRequest("GET", "/", nil), "p")
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	hub2.Hint("p", "epics")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream did not stop on a hint")
	}
}

// slowFlush flushes at once and then holds the handler: the browser sees
// the stream open while the handler has not gone on yet.
type slowFlush struct{ http.ResponseWriter }

func (s slowFlush) Flush() {
	s.ResponseWriter.(http.Flusher).Flush()
	time.Sleep(200 * time.Millisecond)
}

// A hint sent as soon as the stream is open reaches it.
func TestAHintRightAfterTheOpenArrives(t *testing.T) {
	hub := &hints.Hub{Debounce: time.Millisecond, Heartbeat: time.Hour}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.Stream(slowFlush{w}, r, "p")
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	hub.Hint("p", hints.Epics)
	rd := bufio.NewReader(res.Body)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("the hint was lost: %v", err)
		}
		if line == "data:epics\n" {
			return
		}
	}
}

// OnEmit hears every hint that goes out, debounced, with nobody watching.
func TestOnEmitHearsEachDebouncedHint(t *testing.T) {
	heard := make(chan string, 8)
	h := &hints.Hub{Debounce: 20 * time.Millisecond, OnEmit: func(key, topic string) { heard <- key + " " + topic }}
	h.Hint("7", "designs")
	h.Hint("7", "designs") // within the window: one trailing hint
	h.Hint("7", "designs")
	for _, want := range []string{"7 designs", "7 designs"} {
		select {
		case got := <-heard:
			if got != want {
				t.Fatal(got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("not heard:", want)
		}
	}
	select {
	case got := <-heard:
		t.Fatal("one hint too many:", got)
	case <-time.After(60 * time.Millisecond):
	}
}
