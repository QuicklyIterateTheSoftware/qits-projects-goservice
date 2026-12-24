package workspaces

import (
	"cmp"
	"fmt"
	"log/slog"
	"strings"
)

// qits-workspaces names a work item by its qualified id (entityId) and a
// repository by its name within the item's project. Until qits-4915 drops the
// technical ids from its answers, they stand in where the readable name is
// missing: the two functions below, itemOf and repositoryOf, are the only
// place that reads them. Item.name is what an item is called in a request.

// Item is a work item of this service: the id it is stored under, and its
// qualified id; "" for an item without one.
type Item struct {
	ID, QualifiedID string
}

// name is what qits-workspaces is told or asked of the item by: its qualified
// id, else, for an item without one, its id.
func (i Item) name() string { return cmp.Or(i.QualifiedID, i.ID) }

// Is: named, as Agent.Item or an event has it, is this item.
func (i Item) Is(named string) bool {
	return named != "" && (named == i.ID || strings.EqualFold(named, i.QualifiedID))
}

// Repository is a repository as qits-workspaces names it: Name is its name in
// the project of the agent's work item, "" when it could not be looked up.
type Repository struct {
	Name string
	// ID is only for a repository that its name does not find (qits-4915).
	ID string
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

// itemOf is the work item an agent works on: its qualified id, else, for an
// agent dispatched while qits-projects could not be asked, the technical id;
// "" for an agent of no item. The fallback is logged once for each agent.
func (c *Client) itemOf(agentID string, entityID, workID *string) string {
	if named := trimmed(entityID); named != "" {
		return named
	}
	// qits-4915: goes with workId. Until then no agent may lack its entityId.
	id := trimmed(workID)
	if id != "" {
		c.once("item "+agentID, "qits-workspaces names no qualified id for an agent's work item; it is known by its technical id",
			"agent", agentID, "work", id)
	}
	return id
}

// repositoryOf is a repository of an agent's row; the zero Repository when the
// row names none. A missing name is logged once for each repository.
func (c *Client) repositoryOf(name, id *string) Repository {
	r := Repository{Name: trimmed(name), ID: trimmed(id)} // qits-4915: ID goes with repositoryId
	if r.Name == "" && r.ID != "" {
		c.once("repository "+r.ID, "qits-workspaces names no repository name; the repository is known by its technical id", "repository", r.ID)
	}
	return r
}

// once logs a warning the first time it is called with key.
func (c *Client) once(key, message string, args ...any) {
	if _, said := c.said.LoadOrStore(key, true); !said {
		c.log().Warn(message, args...)
	}
}

func (c *Client) log() *slog.Logger { return cmp.Or(c.Log, silent) }

var silent = slog.New(slog.DiscardHandler)

func trimmed(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
