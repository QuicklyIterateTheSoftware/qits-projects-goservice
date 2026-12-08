package refinement

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// Java's size limits, at their shipped values.
const (
	// DesignMaxBytes is qits.projects.refinement-design-max-bytes.
	DesignMaxBytes = 4194304
	// AttachmentMaxBytes is qits.projects.refinement-prompt-attachment-max-bytes.
	AttachmentMaxBytes = 2097152
	// DraftMaxBytes is qits.projects.refinement-prompt-draft-max-bytes.
	DraftMaxBytes = 2097152
)

func badRequest(msg string) error { return app.Errorf(http.StatusBadRequest, "%s", msg) }

func (r Rooms) hint(room store.Refinement, topic string) {
	r.D.RoomHints.Hint(strconv.FormatInt(room.ID, 10), topic)
}

// inUse are the ids of the room's figures its item's dossier holds.
func (r Rooms) inUse(ctx context.Context, room store.Refinement, sourceIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(sourceIDs) == 0 {
		return out, nil
	}
	held, err := r.q().AssetsHeldByEpic(ctx, store.AssetsHeldByEpicParams{EpicID: room.EntityID, Ids: sourceIDs})
	for _, id := range held {
		out[id] = true
	}
	return out, err
}

// ---- designs (Java RefinementDesigns, RefinementDesignController) ----

// Design is a design as the APIs answer it (Java DesignDto); Html only
// where the API carries it.
type Design struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	InUse       bool    `json:"inUse"`
	SourceRoute *string `json:"sourceRoute"`
	HTMLBytes   int32   `json:"htmlBytes"`
	Truncated   bool    `json:"truncated"`
	Version     int64   `json:"version"`
	CreatedBy   string  `json:"createdBy"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	HTML        *string `json:"html"`
}

func designOf(d store.RefinementDesign, withHTML, inUse bool) Design {
	out := Design{ID: d.ID, Title: d.Title, InUse: inUse, SourceRoute: d.SourceRoute, HTMLBytes: d.HtmlBytes, Truncated: d.Truncated,
		Version: d.Version, CreatedBy: d.CreatedBy, CreatedAt: events.Instant(d.CreatedAt), UpdatedAt: events.Instant(d.UpdatedAt)}
	if withHTML {
		out.HTML = &d.Html
	}
	return out
}

// designView is a design as a stale write's body carries it (Java
// DesignView).
type designView struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	SourceRoute *string `json:"sourceRoute"`
	HTMLBytes   int32   `json:"htmlBytes"`
	Truncated   bool    `json:"truncated"`
	Version     int64   `json:"version"`
	CreatedBy   string  `json:"createdBy"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	HTML        string  `json:"html"`
}

// staleWrite is the 409 of a write with an old version: its body carries
// the design as it stands.
type staleWrite struct {
	msg     string
	current designView
}

func (s staleWrite) Error() string { return s.msg }

func (r Rooms) designs(ctx context.Context, room store.Refinement) ([]Design, error) {
	rows, err := r.q().ListDesigns(ctx, room.ID)
	if err != nil {
		return nil, err
	}
	sources := make([]string, len(rows))
	for i, d := range rows {
		sources[i] = d.ID
	}
	used, err := r.inUse(ctx, room, sources)
	if err != nil {
		return nil, err
	}
	out := []Design{}
	for _, d := range rows {
		out = append(out, designOf(d, false, used[d.ID]))
	}
	return out, nil
}

func noDesign() error { return app.Errorf(http.StatusNotFound, "No such design") }

func (r Rooms) design(ctx context.Context, room store.Refinement, id string) (store.RefinementDesign, error) {
	d, err := r.q().GetDesign(ctx, store.GetDesignParams{RefinementIDFk: room.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return d, noDesign()
	}
	return d, err
}

// measure is html's size in UTF-8 bytes; blank and too large are refused.
func measure(html *string) (int32, error) {
	if wording.Blank(html) {
		return 0, badRequest("A design needs its HTML.")
	}
	if len(*html) > DesignMaxBytes {
		return 0, app.Errorf(http.StatusRequestEntityTooLarge, "The design is larger than %d bytes.", DesignMaxBytes)
	}
	return int32(len(*html)), nil
}

// newDesign is the body of a new design (Java NewDesign).
type newDesign struct {
	Title       *string `json:"title"`
	HTML        *string `json:"html"`
	SourceRoute *string `json:"sourceRoute"`
	Truncated   bool    `json:"truncated"`
}

func (r Rooms) addDesign(ctx context.Context, room store.Refinement, req newDesign, by string) (Design, error) {
	if wording.Blank(req.Title) {
		return Design{}, badRequest("A design needs a title.")
	}
	size, err := measure(req.HTML)
	if err != nil {
		return Design{}, err
	}
	id := ids.New().String()
	if err := r.q().InsertDesign(ctx, store.InsertDesignParams{ID: id, RefinementIDFk: room.ID, Title: *req.Title,
		SourceRoute: req.SourceRoute, Html: *req.HTML, HtmlBytes: size, Truncated: req.Truncated, CreatedBy: by,
		CreatedAt: r.D.Clock()}); err != nil {
		return Design{}, err
	}
	r.hint(room, TopicDesigns)
	d, err := r.design(ctx, room, id)
	return designOf(d, false, false), err
}

// designUpdate is the body of a write to a design (Java UpdateDesign): an
// absent html leaves the document as it is.
type designUpdate struct {
	Title     *string `json:"title"`
	HTML      *string `json:"html"`
	Version   *int64  `json:"version"`
	Truncated *bool   `json:"truncated"`
}

func (r Rooms) updateDesign(ctx context.Context, room store.Refinement, id string, req designUpdate) (Design, error) {
	if wording.Blank(req.Title) {
		return Design{}, badRequest("A design needs a title.")
	}
	var size int32
	if req.HTML != nil {
		var err error
		if size, err = measure(req.HTML); err != nil {
			return Design{}, err
		}
	}
	var saved store.RefinementDesign
	err := r.inTx(ctx, func(q *store.Queries) error {
		row, err := q.GetDesignForUpdate(ctx, store.GetDesignForUpdateParams{RefinementIDFk: room.ID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return noDesign()
		}
		if err != nil {
			return err
		}
		if req.Version == nil {
			return badRequest("A write to an existing design must carry its version.")
		}
		if row.Version != *req.Version {
			return staleWrite{msg: fmt.Sprintf("This design was written since you read it (version %d, you sent %d).", row.Version,
				*req.Version), current: designView{ID: row.ID, Title: row.Title, SourceRoute: row.SourceRoute, HTMLBytes: row.HtmlBytes,
				Truncated: row.Truncated, Version: row.Version, CreatedBy: row.CreatedBy, CreatedAt: events.Instant(row.CreatedAt),
				UpdatedAt: events.Instant(row.UpdatedAt), HTML: row.Html}}
		}
		p := store.SaveDesignParams{ID: row.ID, Title: *req.Title, SourceRoute: row.SourceRoute, Html: row.Html,
			HtmlBytes: row.HtmlBytes, Truncated: row.Truncated, Version: row.Version + 1, UpdatedAt: r.D.Clock()}
		if req.HTML != nil {
			p.Html, p.HtmlBytes, p.Truncated = *req.HTML, size, req.Truncated != nil && *req.Truncated
		}
		saved, err = q.SaveDesign(ctx, p)
		return err
	})
	if err != nil {
		return Design{}, err
	}
	r.hint(room, TopicDesigns)
	return designOf(saved, false, false), nil
}

func (r Rooms) deleteDesign(ctx context.Context, room store.Refinement, id string) error {
	n, err := r.q().DeleteDesign(ctx, store.DeleteDesignParams{RefinementIDFk: room.ID, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return noDesign()
	}
	r.hint(room, TopicDesigns)
	return nil
}

// ---- the prompt draft (Java RefinementPromptDrafts, RefinementPromptDraftController) ----

// Draft is the room's prompt draft as the APIs answer it (Java DraftDto).
type Draft struct {
	Content              string  `json:"content"`
	SerializedPrompt     *string `json:"serializedPrompt"`
	PromptVersion        int64   `json:"promptVersion"`
	LastRunAt            *string `json:"lastRunAt"`
	LastRunPromptVersion *int64  `json:"lastRunPromptVersion"`
	LastRunCommandID     *string `json:"lastRunCommandId"`
	UpdatedAt            string  `json:"updatedAt"`
}

func draftOf(d store.RefinementPromptDraft) Draft {
	return Draft{Content: d.Content, SerializedPrompt: d.SerializedPrompt, PromptVersion: d.PromptVersion,
		LastRunAt: events.InstantPtr(d.LastRunAt), LastRunPromptVersion: d.LastRunPromptVersion, LastRunCommandID: d.LastRunCommandID,
		UpdatedAt: events.Instant(d.UpdatedAt)}
}

func (r Rooms) draft(ctx context.Context, room store.Refinement) (Draft, error) {
	d, err := r.q().GetPromptDraft(ctx, room.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, app.Errorf(http.StatusNotFound, "No draft")
	}
	return draftOf(d), err
}

// draftWrite is the body of a draft save (Java SaveRequest).
type draftWrite struct {
	Content          *string `json:"content"`
	SerializedPrompt *string `json:"serializedPrompt"`
}

// wellFormed is Jackson's readTree that fails on trailing tokens: an empty
// document reads as a missing node, so it passes.
func wellFormed(content string) bool {
	return strings.Trim(content, " \t\r\n") == "" || json.Valid([]byte(content))
}

func (r Rooms) saveDraft(ctx context.Context, room store.Refinement, req draftWrite) (Draft, error) {
	if req.Content == nil {
		return Draft{}, badRequest("A draft needs content.")
	}
	size := len(*req.Content)
	if req.SerializedPrompt != nil {
		size += len(*req.SerializedPrompt)
	}
	if size > DraftMaxBytes {
		return Draft{}, app.Errorf(http.StatusRequestEntityTooLarge, "The draft is larger than %d bytes.", DraftMaxBytes)
	}
	if !wellFormed(*req.Content) {
		return Draft{}, badRequest("The draft content is not well-formed JSON.")
	}
	d, err := r.q().UpsertPromptDraft(ctx, store.UpsertPromptDraftParams{RefinementIDFk: room.ID, Content: *req.Content,
		SerializedPrompt: req.SerializedPrompt, UpdatedAt: r.D.Clock()})
	if err != nil {
		return Draft{}, err
	}
	r.hint(room, TopicPromptDraft)
	return draftOf(d), nil
}

func (r Rooms) deleteDraft(ctx context.Context, room store.Refinement) error {
	if err := r.q().DeletePromptDraft(ctx, room.ID); err != nil {
		return err
	}
	r.hint(room, TopicPromptDraft)
	return nil
}

// ---- the prompt images (Java RefinementPromptAttachments, RefinementPromptAttachmentController) ----

// Attachment is a prompt image as the APIs answer it (Java AttachmentDto);
// the bytes only where the API carries them.
type Attachment struct {
	ID         string  `json:"id"`
	MimeType   string  `json:"mimeType"`
	Label      string  `json:"label"`
	Source     string  `json:"source"`
	InUse      bool    `json:"inUse"`
	CreatedAt  string  `json:"createdAt"`
	DataBase64 *string `json:"dataBase64"`
}

func attachmentOf(a store.RefinementPromptAttachment, withBytes, inUse bool) Attachment {
	out := Attachment{ID: a.ID, MimeType: a.MimeType, Label: a.Label, Source: a.Source, InUse: inUse,
		CreatedAt: events.Instant(a.CreatedAt)}
	if withBytes {
		data := base64.StdEncoding.EncodeToString(a.Bytes)
		out.DataBase64 = &data
	}
	return out
}

func (r Rooms) attachments(ctx context.Context, room store.Refinement) ([]Attachment, error) {
	rows, err := r.q().ListPromptAttachments(ctx, room.ID)
	if err != nil {
		return nil, err
	}
	sources := make([]string, len(rows))
	for i, a := range rows {
		sources[i] = a.ID
	}
	used, err := r.inUse(ctx, room, sources)
	if err != nil {
		return nil, err
	}
	out := []Attachment{}
	for _, a := range rows {
		out = append(out, attachmentOf(a, true, used[a.ID]))
	}
	return out, nil
}

func noAttachment() error { return app.Errorf(http.StatusNotFound, "No such attachment") }

func (r Rooms) attachment(ctx context.Context, room store.Refinement, id string) (store.RefinementPromptAttachment, error) {
	a, err := r.q().GetPromptAttachment(ctx, store.GetPromptAttachmentParams{RefinementIDFk: room.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return a, noAttachment()
	}
	return a, err
}

// image is the body of a new or replacing image (Java NewAttachment); its
// mimeType is read from the bytes, never from the body.
type image struct {
	Label      *string `json:"label"`
	Source     *string `json:"source"`
	DataBase64 *string `json:"dataBase64"`
}

// decode is Java's basic Base64 decoder: the standard alphabet, padding
// optional but correct when present, no line breaks.
func decode(data *string) ([]byte, error) {
	if wording.Blank(data) {
		return nil, badRequest("The attachment carries no data.")
	}
	enc := base64.RawStdEncoding
	if strings.HasSuffix(*data, "=") {
		enc = base64.StdEncoding
	}
	raw, err := enc.DecodeString(*data)
	if err != nil || strings.ContainsAny(*data, "\r\n") {
		return nil, badRequest("The attachment data is not valid base64.")
	}
	if len(raw) > AttachmentMaxBytes {
		return nil, app.Errorf(http.StatusRequestEntityTooLarge, "The image is larger than %d bytes.", AttachmentMaxBytes)
	}
	return raw, nil
}

// sniff is the image's type, read from its first bytes: PNG or JPEG.
func sniff(b []byte) (string, error) {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png", nil
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg", nil
	}
	return "", badRequest("Only PNG and JPEG images can be attached.")
}

func sourceOf(s *string) (string, error) {
	if s == nil || (*s != "SKETCH" && *s != "PASTE") {
		return "", badRequest("The attachment source must be SKETCH or PASTE.")
	}
	return *s, nil
}

// labelOf is the label, or a 400 (qits-3441; Java
// RefinementPromptAttachments.labelOf): a missing or blank one names nothing
// and is refused before anything is stored. Stored as sent, never trimmed.
func labelOf(label *string) (string, error) {
	if label == nil || strings.TrimSpace(*label) == "" {
		return "", badRequest("The attachment carries no label.")
	}
	return *label, nil
}

// readImage checks the body in Java's order: the data, then its type.
func readImage(req image) (data []byte, mime string, err error) {
	if data, err = decode(req.DataBase64); err != nil {
		return nil, "", err
	}
	mime, err = sniff(data)
	return data, mime, err
}

func (r Rooms) addAttachment(ctx context.Context, room store.Refinement, req image) (Attachment, error) {
	data, mime, err := readImage(req)
	if err != nil {
		return Attachment{}, err
	}
	source, err := sourceOf(req.Source)
	if err != nil {
		return Attachment{}, err
	}
	label, err := labelOf(req.Label)
	if err != nil {
		return Attachment{}, err
	}
	row := store.InsertPromptAttachmentParams{ID: ids.New().String(), RefinementIDFk: room.ID, MimeType: mime, Label: label,
		Source: source, Bytes: data, CreatedAt: r.D.Clock()}
	if err := r.q().InsertPromptAttachment(ctx, row); err != nil {
		return Attachment{}, err
	}
	r.hint(room, TopicPromptAttachments)
	return attachmentOf(store.RefinementPromptAttachment(row), false, false), nil
}

func (r Rooms) replaceAttachment(ctx context.Context, room store.Refinement, id string, req image) (Attachment, error) {
	data, mime, err := readImage(req)
	if err != nil {
		return Attachment{}, err
	}
	if _, err := r.attachment(ctx, room, id); err != nil {
		return Attachment{}, err
	}
	source, err := sourceOf(req.Source)
	if err != nil {
		return Attachment{}, err
	}
	label, err := labelOf(req.Label)
	if err != nil {
		return Attachment{}, err
	}
	row, err := r.q().ReplacePromptAttachment(ctx, store.ReplacePromptAttachmentParams{RefinementIDFk: room.ID, ID: id,
		MimeType: mime, Label: label, Source: source, Bytes: data})
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, noAttachment()
	}
	if err != nil {
		return Attachment{}, err
	}
	r.hint(room, TopicPromptAttachments)
	return attachmentOf(row, false, false), nil
}

func (r Rooms) deleteAttachment(ctx context.Context, room store.Refinement, id string) error {
	n, err := r.q().DeletePromptAttachment(ctx, store.DeletePromptAttachmentParams{RefinementIDFk: room.ID, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return noAttachment()
	}
	r.hint(room, TopicPromptAttachments)
	return nil
}

// ---- the figures an epic's dossier inlines (Java DossierFigures) ----

// Figure is the epic's room's sketch (kind IMAGE) or design (DESIGN), as
// the dossier copies it.
func (r Rooms) Figure(ctx context.Context, epicID, sourceID, kind string) (app.Figure, error) {
	room, err := r.q().GetRefinementByEntity(ctx, epicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Figure{}, app.Errorf(http.StatusNotFound, "No refinement is open for epic %s", epicID)
	}
	if err != nil {
		return app.Figure{}, err
	}
	if kind == "IMAGE" {
		a, err := r.attachment(ctx, room, sourceID)
		return app.Figure{ID: a.ID, MimeType: a.MimeType, Label: a.Label, Bytes: a.Bytes}, err
	}
	d, err := r.design(ctx, room, sourceID)
	return app.Figure{ID: d.ID, MimeType: "text/html", Label: d.Title, Bytes: []byte(d.Html)}, err
}
