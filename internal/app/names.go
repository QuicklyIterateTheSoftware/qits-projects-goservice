package app

import (
	"context"
	"sync"
	"time"
)

// How long a project's repository names are used before they are read again,
// how long the githost is left alone after a read that failed, and how long an
// answer waits for a name.
const (
	namesFresh = 30 * time.Second
	namesRetry = 10 * time.Second
	namesWait  = 2 * time.Second
)

// repositoryNames holds the repository names of each project as the githost
// last gave them, so that the reads of work ask it once, not once per row.
type repositoryNames struct {
	mu sync.Mutex
	// byProject is by the project's slug.
	byProject map[string]projectNames
}

type projectNames struct {
	// names are by repository id; "" for an id that has no name.
	names map[string]string
	// until is when they are read again; failed says that the last read failed.
	until  time.Time
	failed bool
}

// knows tells whether every id was looked up.
func (p projectNames) knows(ids []string) bool {
	for _, id := range ids {
		if _, ok := p.names[id]; !ok {
			return false
		}
	}
	return true
}

// RepositoryNames are the names of the repositories ids of the project with
// this slug, by id, for an answer to show. It never fails and waits two seconds at most: a name
// that cannot be read is missing, or is the one last read. To act on a name,
// ask the githost.
func (d *Deps) RepositoryNames(ctx context.Context, slug string, ids ...string) map[string]string {
	if len(ids) == 0 || slug == "" || d.Githost == nil {
		return nil
	}
	d.names.mu.Lock()
	had := d.names.byProject[slug]
	d.names.mu.Unlock()
	if time.Now().Before(had.until) && (had.failed || had.knows(ids)) {
		return had.names
	}
	limited, stop := context.WithTimeout(ctx, namesWait)
	defer stop()
	repos, err := d.Githost.ProjectRepositories(limited, slug)
	read := projectNames{names: had.names, until: time.Now().Add(namesRetry), failed: true}
	if err != nil {
		if ctx.Err() != nil {
			return had.names // the caller left: that says nothing of the githost
		}
		d.Log.Warn("could not read the names of a project's repositories", "project", slug, "error", err)
	} else {
		read = projectNames{names: make(map[string]string, len(repos)+len(ids)), until: time.Now().Add(namesFresh)}
		for id := range had.names { // one looked up before stays looked up
			read.names[id] = ""
		}
		for _, id := range ids {
			read.names[id] = ""
		}
		for _, r := range repos {
			read.names[r.ID] = ""
			if r.Name != nil {
				read.names[r.ID] = *r.Name
			}
		}
	}
	d.names.mu.Lock()
	defer d.names.mu.Unlock()
	if d.names.byProject == nil {
		d.names.byProject = map[string]projectNames{}
	}
	d.names.byProject[slug] = read
	return read.names
}
