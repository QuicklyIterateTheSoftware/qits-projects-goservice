package app

import (
	"context"
	"maps"
	"slices"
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
	// sought are the names somebody looked up, found or not.
	sought map[string]bool
	// until is when they are read again; failed says that the last read failed.
	until  time.Time
	failed bool
}

// knows tells whether every id and every name was looked up.
func (p projectNames) knows(ids, names []string) bool {
	for _, id := range ids {
		if _, ok := p.names[id]; !ok {
			return false
		}
	}
	for _, name := range names {
		if !p.sought[name] {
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
	return d.repositoryNames(ctx, slug, ids, nil)
}

// RepositoryIDs are the ids of the project's repositories with these names, by
// name, for an answer to show: as RepositoryNames reads them.
func (d *Deps) RepositoryIDs(ctx context.Context, slug string, names ...string) map[string]string {
	out := map[string]string{}
	for id, name := range d.repositoryNames(ctx, slug, nil, names) {
		if slices.Contains(names, name) {
			out[name] = id
		}
	}
	return out
}

func (d *Deps) repositoryNames(ctx context.Context, slug string, ids, names []string) map[string]string {
	if len(ids)+len(names) == 0 || slug == "" || d.Githost == nil {
		return nil
	}
	d.names.mu.Lock()
	had := d.names.byProject[slug]
	d.names.mu.Unlock()
	if time.Now().Before(had.until) && (had.failed || had.knows(ids, names)) {
		return had.names
	}
	limited, stop := context.WithTimeout(ctx, namesWait)
	defer stop()
	repos, err := d.Githost.ProjectRepositories(limited, slug)
	read := projectNames{names: had.names, sought: had.sought, until: time.Now().Add(namesRetry), failed: true}
	if err != nil {
		if ctx.Err() != nil {
			return had.names // the caller left: that says nothing of the githost
		}
		d.Log.Warn("could not read the names of a project's repositories", "project", slug, "error", err)
	} else {
		read = projectNames{names: make(map[string]string, len(repos)+len(ids)), sought: map[string]bool{}, until: time.Now().Add(namesFresh)}
		maps.Copy(read.sought, had.sought)
		for _, name := range names {
			read.sought[name] = true
		}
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
