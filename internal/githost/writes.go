package githost

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// LastBackup is how a repository's last backup ended on the githost.
type LastBackup struct {
	Outcome string  `json:"outcome"`
	At      *string `json:"at"`
	Detail  *string `json:"detail"`
}

// RepositoryRecord is a full repository row returned by the githost catalog API.
type RepositoryRecord struct {
	Name       *string     `json:"name"`
	BackupURL  *string     `json:"backupUrl"`
	MainBranch *string     `json:"mainBranch"`
	Archetype  *string     `json:"archetype"`
	Component  *string     `json:"component"`
	LastBackup *LastBackup `json:"lastBackup"`
	CloneURL   *string     `json:"cloneUrl"`
}

// StatusError is a 4xx refusal returned by the githost API.
type StatusError struct {
	Status  int
	Code    string
	Message string
}

func (e *StatusError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("githost answered %d", e.Status)
}

// Branch is one branch row from GET /githost/api/repositories/{id}/branches.
type Branch struct {
	Name string `json:"name"`
	// Sha is the branch's commit; "" from a git host before qits-5068.
	Sha string `json:"sha"`
	// Ahead counts the commits the main branch lacks; nil when not counted.
	Ahead *int `json:"ahead"`
}

// ListBranches reads the branches of the project's repository, named by its
// name, or by its id when it has none. Any 404 is a failure: a ticket is closed
// on a branch that is not there, and a name that leads nowhere does not say so.
func (c *Client) ListBranches(ctx context.Context, slug, name string) ([]Branch, error) {
	at, err := repositoryPath(slug, name, "/branches", nil)
	if err != nil {
		return nil, err
	}
	status, body, err := c.do(ctx, http.MethodGet, at, nil)
	switch {
	case err != nil:
		return nil, err
	case status != http.StatusOK:
		return nil, answered(status, body)
	}
	var answer struct {
		Branches []Branch `json:"branches"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("githost: a branch list that is no JSON: %w", err)
	}
	return answer.Branches, nil
}

// CreateWrapper calls POST /githost/api/projects/{project}/wrapper-repository.
// The project goes by its id: it is new to the githost, which learns its slug here.
func (c *Client) CreateWrapper(ctx context.Context, projectID, slug, upstream string) (RepositoryRecord, error) {
	payload := map[string]any{"slug": slug}
	if strings.TrimSpace(upstream) != "" {
		payload["upstream"] = upstream
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return RepositoryRecord{}, err
	}
	status, body, err := c.do(ctx, http.MethodPost, "/githost/api/projects/"+url.PathEscape(projectID)+"/wrapper-repository", raw)
	if err != nil {
		return RepositoryRecord{}, err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return RepositoryRecord{}, statusOrAnswered(status, body)
	}
	var rec RepositoryRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return RepositoryRecord{}, fmt.Errorf("githost: a wrapper row that is no JSON: %w", err)
	}
	return rec, nil
}

// EnsureAgentConfig calls POST /githost/api/projects/{project}/agent-config-repository.
func (c *Client) EnsureAgentConfig(ctx context.Context, slug string) (RepositoryRecord, bool, error) {
	status, body, err := c.do(ctx, http.MethodPost, "/githost/api/projects/"+url.PathEscape(slug)+"/agent-config-repository", nil)
	if err != nil {
		return RepositoryRecord{}, false, err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return RepositoryRecord{}, false, statusOrAnswered(status, body)
	}
	var rec RepositoryRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return RepositoryRecord{}, false, fmt.Errorf("githost: an agent-config row that is no JSON: %w", err)
	}
	return rec, status == http.StatusCreated, nil
}

// DeleteProjectRepositories calls DELETE /githost/api/projects/{project}/repositories.
// Nil means they are gone, and the caller removes the project: deleted now, or
// the githost knows no such project and lists no repository of it. A row can
// outlive its project there, and then only the project's id leads to it, no
// slug: so the list is asked by the id. Any other 404 is a failure, and no
// refusal of the githost's.
func (c *Client) DeleteProjectRepositories(ctx context.Context, projectID, slug string) error {
	raw, err := json.Marshal(map[string]string{"confirm": slug})
	if err != nil {
		return err
	}
	status, body, err := c.do(ctx, http.MethodDelete, "/githost/api/projects/"+url.PathEscape(slug)+"/repositories", raw)
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusOK || status == http.StatusNoContent:
		return nil
	case missing(status, body, noSuchProject):
		left, err := c.repositoriesOf(ctx, projectID)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("githost: it knows no project %s, but holds %d repositories of it", slug, len(left))
		}
		return err
	case status == http.StatusNotFound:
		return answered(status, body)
	}
	return statusOrAnswered(status, body)
}

func statusOrAnswered(status int, body []byte) error {
	if status >= 400 && status < 500 {
		var problem struct {
			Message string `json:"message"`
			Error   string `json:"error"`
			Code    string `json:"code"`
		}
		if json.Unmarshal(body, &problem) == nil && problem.Message != "" {
			code := problem.Code
			if code == "" {
				code = problem.Error
			}
			return &StatusError{Status: status, Code: code, Message: problem.Message}
		}
		return &StatusError{Status: status, Message: strings.TrimSpace(string(body))}
	}
	return answered(status, body)
}
