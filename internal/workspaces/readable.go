package workspaces

import (
	"cmp"
	"fmt"
	"log/slog"
	"strings"
)

// qits-workspaces names a work item by its qualified id (entityId) and a
// repository by its project's slug and its name. What it does not know it
// leaves out, and nothing here stands in for that. Item.name is what an item
// is called in a request.

// Item is a work item of this service: the id it is stored under, and its
// qualified id. Every item has one; "" is one that could not be read now, and
// no agent is told to be that item's.
type Item struct {
	ID, QualifiedID string
}

// name is what qits-workspaces is told or asked of the item by: its qualified
// id, else, for an item without one, its id.
func (i Item) name() string { return cmp.Or(i.QualifiedID, i.ID) }

// Is: named, as Agent.Item has it, is this item.
func (i Item) Is(named string) bool {
	return named != "" && strings.EqualFold(named, i.QualifiedID)
}

// Repository is a repository as qits-workspaces names it, up to ten minutes
// old. The zero Repository is one of which nothing is known now: that is no
// answer that there is none.
type Repository struct {
	// ProjectSlug is the project it belongs to, and Name its name in there.
	// A qits-workspaces from before the slug answers the name alone.
	ProjectSlug, Name string
	// Gone: the git host has no such repository any more.
	Gone bool
}

// ByItem are the agents of each of items, by the item's ID, in their order.
// The items were asked for, so an agent that names another one is a mismatch
// between the two services: it is no item's agent here, and that is logged.
func ByItem(log *slog.Logger, agents []Agent, items ...Item) map[string][]Agent {
	out := map[string][]Agent{}
next:
	for _, a := range agents {
		for _, i := range items {
			if i.Is(a.Item) {
				out[i.ID] = append(out[i.ID], a)
				continue next
			}
		}
		if log != nil {
			log.Warn("qits-workspaces answered an agent that works on none of the items asked for; it is not counted",
				"agent", a.AgentID, "names", a.Item, "asked", len(items))
		}
	}
	return out
}

// OnItem are those of agents, the answer to a question for item alone, that
// work on it. When one of them does not, it is not known who works on item,
// which is an error beside the others.
func OnItem(log *slog.Logger, agents []Agent, item Item) ([]Agent, error) {
	on := ByItem(log, agents, item)[item.ID]
	if n := len(agents) - len(on); n > 0 {
		return on, fmt.Errorf("qits-workspaces answered %d agents for work item %s that it says work on another", n, cmp.Or(item.QualifiedID, item.ID))
	}
	return on, nil
}

// itemOf is the qualified id of the work item an agent works on; "" for an
// agent of no item, and when it is not known.
func itemOf(row map[string]any) string { return trimmed(row["entityId"]) }

// repositoryOf is the repository of an agent's row, or of a branch's in it.
func repositoryOf(row map[string]any) Repository {
	gone, _ := row["repositoryGone"].(bool)
	return Repository{ProjectSlug: trimmed(row["repositoryProjectSlug"]), Name: trimmed(row["repositoryName"]), Gone: gone}
}

func (c *Client) log() *slog.Logger { return cmp.Or(c.Log, silent) }

var silent = slog.New(slog.DiscardHandler)

func trimmed(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}
