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
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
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

func (r Rooms) hint(room Room, topic string) {
	r.D.RoomHints.Hint(strconv.FormatInt(room.ID, 10), topic)
}

// inUse are the ids of the room's figures its item's dossier holds.
func (r Rooms) inUse(ctx context.Context, room Room, sourceIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(sourceIDs) == 0 {
		return out, nil
	}
	held, err := r.q().DossierFiguresHeldByEntity(ctx, store.DossierFiguresHeldByEntityParams{EntityID: room.EntityID, Ids: sourceIDs})
	for _, id := range held {
		out[id] = true
	}
	return out, err
}

// ---- designs (Java RefinementDesigns, RefinementDesignController) ----

// The shapes of the API, as docs/openapi.yml has them.
type (
	Design     = apigen.DesignDto
	designView = apigen.DesignAsStored
	Draft      = apigen.DraftDto
	Attachment = apigen.AttachmentDto
)

func designOf(d store.RefinementDesign, withHTML, inUse bool) Design {
	out := Design{ID: d.ID, Title: d.Title, InUse: inUse, SourceRoute: d.SourceRoute, HtmlBytes: d.HtmlBytes, Truncated: d.Truncated,
		Version: d.Version, CreatedBy: d.CreatedBy, CreatedAt: events.Raw(d.CreatedAt), UpdatedAt: events.Raw(d.UpdatedAt),
		Html: nil}
	if withHTML {
		out.Html = &d.Html
	}
	return out
}

// staleWrite is the 409 of a write with an old version: its body carries
// the design as it stands.
type staleWrite struct {
	msg     string
	current designView
}

func (s staleWrite) Error() string { return s.msg }

func (r Rooms) designs(ctx context.Context, room Room) ([]Design, error) {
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

func (r Rooms) design(ctx context.Context, room Room, id string) (store.RefinementDesign, error) {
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
type newDesign = apigen.NewDesign

// stillHeld is right.Still, its 409 a 503: a design's 409 carries the design.
func stillHeld(ctx context.Context, right access.Right, q *store.Queries) error {
	err := right.Still(ctx, q)
	var refused *app.HTTPError
	if errors.As(err, &refused) && refused.Status == http.StatusConflict {
		return app.Errorf(http.StatusServiceUnavailable, "%s", refused.Message)
	}
	return err
}

func (r Rooms) addDesign(ctx context.Context, right access.Right, room Room, req newDesign, by string) (Design, error) {
	if wording.Strip(req.Title) == "" {
		return Design{}, badRequest("A design needs a title.")
	}
	size, err := measure(&req.Html)
	if err != nil {
		return Design{}, err
	}
	id := ids.New().String()
	if err := r.inTx(ctx, func(q *store.Queries) error {
		if err := stillHeld(ctx, right, q); err != nil {
			return err
		}
		return q.InsertDesign(ctx, store.InsertDesignParams{ID: id, RefinementIDFk: room.ID, Title: req.Title,
			SourceRoute: req.SourceRoute, Html: req.Html, HtmlBytes: size, Truncated: enum.Or(req.Truncated), CreatedBy: by,
			CreatedAt: r.D.Clock()})
	}); err != nil {
		return Design{}, err
	}
	r.hint(room, TopicDesigns)
	d, err := r.design(ctx, room, id)
	return designOf(d, false, false), err
}

// designUpdate is the body of a write to a design (Java UpdateDesign): an
// absent html leaves the document as it is.
type designUpdate = apigen.UpdateDesign

func (r Rooms) updateDesign(ctx context.Context, right access.Right, room Room, id string, req designUpdate) (Design, error) {
	if wording.Strip(req.Title) == "" {
		return Design{}, badRequest("A design needs a title.")
	}
	version, err := app.Member[int64](req.Version, "designUpdate", "version")
	if err != nil {
		return Design{}, err
	}
	var size int32
	if req.Html != nil {
		if size, err = measure(req.Html); err != nil {
			return Design{}, err
		}
	}
	var saved store.RefinementDesign
	err = r.inTx(ctx, func(q *store.Queries) error {
		if err := stillHeld(ctx, right, q); err != nil {
			return err
		}
		row, err := q.GetDesignForUpdate(ctx, store.GetDesignForUpdateParams{RefinementIDFk: room.ID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return noDesign()
		}
		if err != nil {
			return err
		}
		if version == nil {
			return badRequest("A write to an existing design must carry its version.")
		}
		if row.Version != *version {
			return staleWrite{msg: fmt.Sprintf("This design was written since you read it (version %d, you sent %d).", row.Version,
				*version), current: designView{ID: row.ID, Title: row.Title, SourceRoute: row.SourceRoute, HtmlBytes: row.HtmlBytes,
				Truncated: row.Truncated, Version: row.Version, CreatedBy: row.CreatedBy, CreatedAt: events.Raw(row.CreatedAt),
				UpdatedAt: events.Raw(row.UpdatedAt), Html: row.Html}}
		}
		p := store.SaveDesignParams{ID: row.ID, Title: req.Title, SourceRoute: row.SourceRoute, Html: row.Html,
			HtmlBytes: row.HtmlBytes, Truncated: row.Truncated, Version: row.Version + 1, UpdatedAt: r.D.Clock()}
		if req.Html != nil {
			p.Html, p.HtmlBytes, p.Truncated = *req.Html, size, req.Truncated != nil && *req.Truncated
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

func (r Rooms) deleteDesign(ctx context.Context, room Room, id string) error {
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

func draftOf(d store.RefinementPromptDraft) Draft {
	return Draft{Content: d.Content, SerializedPrompt: d.SerializedPrompt, PromptVersion: d.PromptVersion,
		LastRunAt: events.RawPtr(d.LastRunAt), LastRunPromptVersion: d.LastRunPromptVersion, LastRunCommandID: d.LastRunCommandID,
		UpdatedAt: events.Raw(d.UpdatedAt)}
}

func (r Rooms) draft(ctx context.Context, room Room) (Draft, error) {
	d, err := r.q().GetPromptDraft(ctx, room.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, app.Errorf(http.StatusNotFound, "No draft")
	}
	return draftOf(d), err
}

// draftWrite is the body of a draft save (Java SaveRequest).
type draftWrite = apigen.SaveRequest

// wellFormed is Jackson's readTree that fails on trailing tokens: an empty
// document reads as a missing node, so it passes.
func wellFormed(content string) bool {
	return strings.Trim(content, " \t\r\n") == "" || json.Valid([]byte(content))
}

func (r Rooms) saveDraft(ctx context.Context, room Room, req draftWrite) (Draft, error) {
	content, err := app.Member[string](req.Content, "draftWrite", "content")
	if err != nil {
		return Draft{}, err
	}
	if content == nil {
		return Draft{}, badRequest("A draft needs content.")
	}
	size := len(*content)
	if req.SerializedPrompt != nil {
		size += len(*req.SerializedPrompt)
	}
	if size > DraftMaxBytes {
		return Draft{}, app.Errorf(http.StatusRequestEntityTooLarge, "The draft is larger than %d bytes.", DraftMaxBytes)
	}
	if !wellFormed(*content) {
		return Draft{}, badRequest("The draft content is not well-formed JSON.")
	}
	d, err := r.q().UpsertPromptDraft(ctx, store.UpsertPromptDraftParams{RefinementIDFk: room.ID, Content: *content,
		SerializedPrompt: req.SerializedPrompt, UpdatedAt: r.D.Clock()})
	if err != nil {
		return Draft{}, err
	}
	r.hint(room, TopicPromptDraft)
	return draftOf(d), nil
}

func (r Rooms) deleteDraft(ctx context.Context, room Room) error {
	if err := r.q().DeletePromptDraft(ctx, room.ID); err != nil {
		return err
	}
	r.hint(room, TopicPromptDraft)
	return nil
}

// ---- the prompt images (Java RefinementPromptAttachments, RefinementPromptAttachmentController) ----

func attachmentOf(a store.RefinementPromptAttachment, withBytes, inUse bool) Attachment {
	out := Attachment{ID: a.ID, MimeType: a.MimeType, Label: a.Label, Source: a.Source, InUse: inUse,
		CreatedAt:  events.Raw(a.CreatedAt),
		DataBase64: nil}
	if withBytes {
		data := base64.StdEncoding.EncodeToString(a.Bytes)
		out.DataBase64 = &data
	}
	return out
}

func (r Rooms) attachments(ctx context.Context, room Room) ([]Attachment, error) {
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

func (r Rooms) attachment(ctx context.Context, room Room, id string) (store.RefinementPromptAttachment, error) {
	a, err := r.q().GetPromptAttachment(ctx, store.GetPromptAttachmentParams{RefinementIDFk: room.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return a, noAttachment()
	}
	return a, err
}

// image is the body of a new or replacing image (Java NewAttachment); its
// mimeType is read from the bytes, never from the body.
type image = apigen.NewAttachment

// decode is Java's basic Base64 decoder: the standard alphabet, padding
// optional but correct when present, no line breaks.
func decode(data *string) ([]byte, error) {
	if wording.Blank(data) {
		return nil, badRequest("The attachment carries no data.")
	}
	raw, ok := imagetype.Decode(*data)
	if !ok {
		return nil, badRequest("The attachment data is not valid base64.")
	}
	if len(raw) > AttachmentMaxBytes {
		return nil, app.Errorf(http.StatusRequestEntityTooLarge, "The image is larger than %d bytes.", AttachmentMaxBytes)
	}
	return raw, nil
}

// sniff is the image's type, read from its first bytes (imagetype.Sniff): a
// prompt takes PNG and JPEG only.
func sniff(b []byte) (string, error) {
	switch t := imagetype.Sniff(b); t {
	case imagetype.PNG, imagetype.JPEG:
		return t, nil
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
	if data, err = decode(&req.DataBase64); err != nil {
		return nil, "", err
	}
	mime, err = sniff(data)
	return data, mime, err
}

func (r Rooms) addAttachment(ctx context.Context, room Room, req image) (Attachment, error) {
	data, mime, err := readImage(req)
	if err != nil {
		return Attachment{}, err
	}
	source, err := sourceOf(&req.Source)
	if err != nil {
		return Attachment{}, err
	}
	label, err := labelOf(&req.Label)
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

func (r Rooms) replaceAttachment(ctx context.Context, room Room, id string, req image) (Attachment, error) {
	data, mime, err := readImage(req)
	if err != nil {
		return Attachment{}, err
	}
	if _, err := r.attachment(ctx, room, id); err != nil {
		return Attachment{}, err
	}
	source, err := sourceOf(&req.Source)
	if err != nil {
		return Attachment{}, err
	}
	label, err := labelOf(&req.Label)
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

func (r Rooms) deleteAttachment(ctx context.Context, room Room, id string) error {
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
	room, err := r.ofEntity(ctx, epicID)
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
