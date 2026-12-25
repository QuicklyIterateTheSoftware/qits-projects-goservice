package work_test

// A project of some 5,000 items, listed whole once and by seven slow callers
// at once (qits-5108). Measured here before the fix: one call allocated ~400
// MiB; the seven reached ~490 MiB of heap over the baseline and took ~44 s.
// After: ~108 MiB, ~105 MiB and ~3 s.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// burstItems is the size of the project: 300 epics, 600 features, 500
// tasks, 123 issues and 3,500 tickets, each with a description of a few KiB.
const burstItems = 5023

// burstSeed fills project $1 with burstItems items, their tree, criteria,
// tags and needs.
const burstSeed = `
insert into entity (id, project_id, archetype, number, title, slug, slug_scope, description, status,
  ticket_type, impetus, assignee, assignee_type, assignee_id, created_by, repository_id, priority, created_at, updated_at, outcome)
select 'e-' || g, $1,
  case when g <= 300 then 'EPIC' when g <= 900 then 'FEATURE' when g <= 1400 then 'TASK'
       when g <= 1523 then 'ISSUE' else 'TICKET' end,
  g,
  'Work item ' || g || ': make the thing behave when the other thing is slow',
  'work-item-' || g, $1,
  '## Context' || E'\n\n' ||
    repeat('The *service* answers a long paragraph of prose, with ` + "`code`" + ` and [a link](http://x.test), so that the excerpt has words in it. ', 6 + g % 6) ||
    E'\n\n## Plan\n\n' ||
    repeat('- a bullet that explains one step of the plan in some detail, number ' || g || E'\n', 20 + (g % 4) * 15) ||
    E'\n` + "```" + `go\nfunc main() { println(\"code block\") }\n` + "```" + `\n',
  case when g <= 1400 then (case when g % 10 < 8 then 'DONE' else 'IMPLEMENTING' end)
       when g <= 1523 then (case when g % 3 = 0 then 'OPEN' else 'RESOLVED' end)
       when g % 20 = 0 then 'DROPPED' when g % 20 = 1 then 'VERIFIED' when g % 20 < 16 then 'DONE'
       else 'READY_FOR_DEV' end,
  case when g > 1523 then (array['BUG','IMPROVEMENT','MAINTENANCE'])[1 + g % 3] end,
  case when g > 1523 or g <= 300 then repeat('Because somebody saw it break in production and asked for it. ', 3 + g % 5) end,
  case when g % 4 = 0 then 'agent-' || (g % 7) end,
  case when g % 4 = 0 then 'AGENT' end,
  case when g % 4 = 0 then ('00000000-0000-0000-0000-00000000000' || (g % 7))::uuid end,
  'dev',
  case when g % 5 < 3 then 'repo-a' end,
  g % 5, now() - (6000 - g) * interval '1 hour', now() - (6000 - g) * interval '30 minute',
  case when g > 1523 and g % 20 = 0 then 'WONT_DO' end
from generate_series(1, 5023) g;

insert into entity_membership (id, parent_id, child_id, position, created_at, updated_at)
select 'e-' || g, 'e-' || p, 'e-' || g, row_number() over (partition by p order by g) - 1, now(), now()
from (select g, case when g <= 900 then 1 + (g - 301) % 300 else 301 + (g - 901) % 600 end as p
      from generate_series(301, 1400) g) s;

insert into entity_acceptance_criterion (entity_id, position, text)
select e.id, k, 'The criterion ' || k || ' holds: the answer is right and fast for ' || e.id
from entity e cross join generate_series(0, 2) k where e.archetype in ('EPIC', 'TICKET', 'FEATURE');

insert into entity_tag (entity_id, tag) select 'e-' || g, 'RESERVED_FOR_HUMAN' from generate_series(1524, 5023) g where g % 20 = 3;

insert into work_need (entity_id, needed_entity_id, status, created_at)
select 'e-' || g, 'e-' || (g - 1), 'DONE', now() from generate_series(1600, 5023) g where g % 7 = 0;
`

// The list of a large project costs what it answers, and a burst of slow
// callers neither holds every answer at once nor sends it uncompressed.
func TestTheWholeListOfALargeProject(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, stmt := range strings.Split(strings.ReplaceAll(burstSeed, "$1", "'"+f.alpha+"'"), ";\n\n") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := f.env.Deps.DB.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	path := api + "/projects/alpha/work"
	// get sends GET with or without Accept-Encoding: gzip, and answers the
	// response with its body as it came.
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	get := func(path string, gz bool) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest("GET", f.env.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+f.admin)
		if gz {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %.300s", path, res.StatusCode, raw)
		}
		return res, raw
	}
	entities := func(raw []byte) []apigen.EntitySummary {
		t.Helper()
		var wl apigen.WorkList
		if err := json.Unmarshal(raw, &wl); err != nil {
			t.Fatal(err)
		}
		return wl.Entities
	}

	// The whole list, uncompressed for a caller that does not ask, and every
	// ticket's and epic's excerpt computed once.
	before := work.Excerpts.Load()
	res, plain := get(path, false)
	if res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("compressed without being asked: %v", res.Header)
	}
	all := entities(plain)
	if len(all) != burstItems {
		t.Fatalf("%d items", len(all))
	}
	if n := work.Excerpts.Load() - before; n != 3800 {
		t.Errorf("the whole list computed %d excerpts, want 3800", n)
	}
	excerpts := 0
	for _, e := range all {
		if e.Excerpt != nil {
			excerpts++
			if !strings.HasPrefix(*e.Excerpt, "The service answers a long paragraph of prose, with code and a link, so") || !strings.HasSuffix(*e.Excerpt, "…") {
				t.Fatalf("%s: excerpt %q", *e.QualifiedID, *e.Excerpt)
			}
		}
	}
	if excerpts != 3800 {
		t.Errorf("%d rows have an excerpt, want 3800", excerpts)
	}

	// (c) gzipped for a caller that asks, the same answer.
	res, zipped := get(path, true)
	if res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("headers %v", res.Header)
	}
	z, err := gzip.NewReader(bytes.NewReader(zipped))
	if err != nil {
		t.Fatal(err)
	}
	unzipped, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unzipped, plain) {
		t.Fatalf("the gzipped answer differs: %d bytes, %d plain", len(unzipped), len(plain))
	}
	t.Logf("the whole list: %d items, %.2f MB of JSON, %.2f MB gzipped", len(all), float64(len(plain))/1e6, float64(len(zipped))/1e6)

	// (a) What one call allocates, the service and the client together; the
	// client reads the body through a small buffer, so nearly all of it is
	// the service's. Measured at qits-5108 on the SQL_ASCII test database
	// (where the description's lead is read as 8000 bytes, not 2000
	// characters): ~108 MiB, gzipped or not, against ~400 MiB before. Some 40
	// MiB of it is apicall encoding the 5.9 MB answer into one buffer
	// (qits-integrations-golib), and some 35 MiB reading the rows.
	const maxAllocated = 140 << 20
	for _, gz := range []bool{false, true} {
		runtime.GC()
		var st0, st1 runtime.MemStats
		runtime.ReadMemStats(&st0)
		start := time.Now()
		n := drain(t, client, f.env.URL+path, f.admin, gz)
		took := time.Since(start)
		runtime.ReadMemStats(&st1)
		allocated := st1.TotalAlloc - st0.TotalAlloc
		t.Logf("one call (gzip %v): %d bytes in %v, allocated %s", gz, n, took.Round(time.Millisecond), mib(allocated))
		if allocated > maxAllocated {
			t.Errorf("one call (gzip %v) allocated %s, over %s", gz, mib(allocated), mib(maxAllocated))
		}
	}

	// (d) A filtered call computes the excerpts of the rows it answers only.
	for _, query := range []string{"?assigneeId=00000000-0000-0000-0000-000000000003&limit=50", "?active=true&limit=50", "?unassigned=true&limit=50",
		"?assignee=agent-1&order=priority&limit=50", "?assigneeId=00000000-0000-0000-0000-0000000000ff"} {
		before := work.Excerpts.Load()
		_, raw := get(path+query, false)
		answered := entities(raw)
		excerpts := work.Excerpts.Load() - before
		if excerpts > int64(len(answered)) || len(answered) > 50 {
			t.Errorf("%s: %d excerpts for %d rows answered", query, excerpts, len(answered))
		}
		if query != "?assigneeId=00000000-0000-0000-0000-0000000000ff" && len(answered) == 0 {
			t.Errorf("%s answers nothing: the case proves nothing", query)
		}
	}

	// (b) Seven callers at once, each reading at 1.5 MB/s through a 16 KiB
	// buffer: the heap stays bounded.
	baseline := heapObjects(true)
	peak := watchHeap()
	start := time.Now()
	var wg sync.WaitGroup
	results := make([]string, 7)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = slowGet(f.env.URL, path, f.admin, 1500<<10)
		}()
	}
	wg.Wait()
	high := peak()
	t.Logf("7 slow callers: %v, peak heap objects %s over %s at rest", time.Since(start).Round(10*time.Millisecond), mib(high-baseline), mib(baseline))
	want := fmt.Sprintf("200 gzip %d", len(plain))
	for _, r := range results {
		if r != want {
			t.Errorf("a slow caller got %q, want %q", r, want)
		}
	}
	if high-baseline > 200<<20 {
		t.Errorf("7 slow callers peaked at %s of heap over the baseline, over 200 MiB", mib(high-baseline))
	}
}

// drain sends GET url and reads the body into nothing; it answers how many
// bytes came.
func drain(t *testing.T, client *http.Client, url, bearer string, gz bool) int64 {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	if gz {
		req.Header.Set("Accept-Encoding", "gzip")
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	n, err := io.CopyBuffer(io.Discard, res.Body, make([]byte, 32<<10))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%d %v", res.StatusCode, err)
	}
	return n
}

func mib(b uint64) string { return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20)) }

// heapObjects is the heap's live and unswept objects, after a collection
// when settled.
func heapObjects(settled bool) uint64 {
	if settled {
		runtime.GC()
	}
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// watchHeap samples heapObjects every 2 ms until the function it answers is
// called, which answers the highest sample.
func watchHeap() func() uint64 {
	var high atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			if h := heapObjects(false); h > high.Load() {
				high.Store(h)
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	return func() uint64 { close(stop); <-done; return high.Load() }
}

// slowGet sends GET path with Accept-Encoding: gzip over a connection with a
// 16 KiB receive buffer, reads the body at rate bytes a second and answers
// "<status> <encoding> <length of the decompressed body>".
func slowGet(base, path, bearer string, rate int) string {
	addr := strings.TrimPrefix(base, "http://")
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return err.Error()
	}
	defer c.Close()
	_ = c.(*net.TCPConn).SetReadBuffer(16 << 10)
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n", path, addr, bearer)
	res, err := http.ReadResponse(bufio.NewReaderSize(c, 16<<10), nil)
	if err != nil {
		return err.Error()
	}
	defer res.Body.Close()
	pause := time.Duration(float64(16<<10) / float64(rate) * float64(time.Second))
	body := io.Reader(&paced{r: res.Body, pause: pause})
	if res.Header.Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(body)
		if err != nil {
			return err.Error()
		}
		body = z
	}
	n, err := io.Copy(io.Discard, body)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%d %s %d", res.StatusCode, res.Header.Get("Content-Encoding"), n)
}

// paced reads at most 16 KiB at a time and pauses after each read.
type paced struct {
	r     io.Reader
	pause time.Duration
}

func (p *paced) Read(b []byte) (int, error) {
	if len(b) > 16<<10 {
		b = b[:16<<10]
	}
	n, err := p.r.Read(b)
	time.Sleep(p.pause)
	return n, err
}
