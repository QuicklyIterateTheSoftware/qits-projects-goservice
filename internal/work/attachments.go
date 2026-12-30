package work

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Work item file attachment limits and serving policy (qits-5882).
const (
	AttachmentMaxBytes     = 10 * 1024 * 1024 // 10 MiB per file
	AttachmentMaxItemBytes = 50 * 1024 * 1024 // 50 MiB total per work item
	AttachmentMaxItemCount = 50               // 50 files per work item
	AttachmentLargeBytes   = 64 * 1024        // 64 KiB large-file threshold

	attachmentCacheControl = "private, max-age=300"
	attachmentDownloadCSP  = "sandbox; default-src 'none'"
)

// AddWorkAttachment answers POST /projects/api/work/{qualifiedId}/attachments.
func (a API) AddWorkAttachment(ctx context.Context, call apigen.AddWorkAttachmentCall) (apigen.AddWorkAttachmentAnswer, error) {
	return app.Refusals[apigen.AddWorkAttachmentAnswer]{
		400: apigen.AddWorkAttachment400,
		403: apigen.AddWorkAttachment403,
		404: apigen.AddWorkAttachment404,
		413: apigen.AddWorkAttachment413,
	}.Of(a.addWorkAttachment(ctx, call))
}

// ListWorkAttachments answers GET /projects/api/work/{qualifiedId}/attachments.
func (a API) ListWorkAttachments(ctx context.Context, call apigen.ListWorkAttachmentsCall) (apigen.ListWorkAttachmentsAnswer, error) {
	return app.Refusals[apigen.ListWorkAttachmentsAnswer]{
		404: apigen.ListWorkAttachments404,
	}.Of(a.listWorkAttachments(ctx, call))
}

// GetWorkAttachment answers GET /projects/api/work/{qualifiedId}/attachments/{attachmentId}.
func (a API) GetWorkAttachment(ctx context.Context, call apigen.GetWorkAttachmentCall) (apigen.GetWorkAttachmentAnswer, error) {
	return app.Refusals[apigen.GetWorkAttachmentAnswer]{
		404: apigen.GetWorkAttachment404,
	}.Of(a.getWorkAttachment(ctx, call))
}

// DeleteWorkAttachment answers DELETE /projects/api/work/{qualifiedId}/attachments/{attachmentId}.
func (a API) DeleteWorkAttachment(ctx context.Context, call apigen.DeleteWorkAttachmentCall) (apigen.DeleteWorkAttachmentAnswer, error) {
	return app.Refusals[apigen.DeleteWorkAttachmentAnswer]{
		403: apigen.DeleteWorkAttachment403,
		404: apigen.DeleteWorkAttachment404,
		409: apigen.DeleteWorkAttachment409,
	}.Of(a.deleteWorkAttachment(ctx, call))
}

// GetWorkAttachmentContent answers GET /projects/api/work/{qualifiedId}/attachments/{attachmentId}/content.
func (a API) GetWorkAttachmentContent(w http.ResponseWriter, r *http.Request) {
	att, err := a.attachmentContent(r.Context(), r.PathValue("qualifiedId"), r.PathValue("attachmentId"))
	if err != nil {
		app.WriteError(w, r, a.D.Log, err)
		return
	}
	serveAttachment(w, att)
}

func (s Service) addWorkAttachment(ctx context.Context, call apigen.AddWorkAttachmentCall) (none apigen.AddWorkAttachmentAnswer, _ error) {
	req, err := app.Body(call.Body)
	if err != nil {
		return none, err
	}
	e, err := s.resolve(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	c := caller.From(ctx)
	if err := access.RequireComment(c, e.ProjectID); err != nil {
		return none, err
	}
	filename, err := validateAttachmentFilename(req.Filename)
	if err != nil {
		return none, err
	}
	data, err := decodeAttachmentData(req.DataBase64)
	if err != nil {
		return none, err
	}
	mimeType, err := resolveAttachmentMimeType(data, req.MimeType)
	if err != nil {
		return none, err
	}
	sum := sha256.Sum256(data)
	var by *string
	if a := c.Author(); a != "" {
		by = &a
	}
	now := s.D.Clock()
	row := store.InsertEntityAttachmentParams{
		ID:         newID(),
		EntityID:   e.ID,
		Filename:   filename,
		MimeType:   mimeType,
		Size:       int32(len(data)),
		Sha256:     hex.EncodeToString(sum[:]),
		Bytes:      data,
		UploadedBy: by,
		CreatedAt:  now,
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.GetEntityForUpdate(ctx, e.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound(call.QualifiedID())
			}
			return err
		}
		if err := checkAttachmentQuota(ctx, q, e.ID, 1, int64(len(data))); err != nil {
			return err
		}
		return q.InsertEntityAttachment(ctx, row)
	})
	if err != nil {
		return none, err
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	dto := s.attachmentDto(ctx, e, store.ListEntityAttachmentsMetaRow{
		ID:         row.ID,
		EntityID:   row.EntityID,
		Filename:   row.Filename,
		MimeType:   row.MimeType,
		Size:       row.Size,
		Sha256:     row.Sha256,
		UploadedBy: row.UploadedBy,
		CreatedAt:  row.CreatedAt,
	}, map[string]*string{})
	return apigen.AddWorkAttachment201(dto), nil
}

func (s Service) listWorkAttachments(ctx context.Context, call apigen.ListWorkAttachmentsCall) (none apigen.ListWorkAttachmentsAnswer, _ error) {
	e, err := s.resolveReadable(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	list, err := s.attachmentsOf(ctx, e)
	if err != nil {
		return none, err
	}
	return apigen.ListWorkAttachments200(apigen.WorkAttachmentList{Attachments: list}), nil
}

func (s Service) getWorkAttachment(ctx context.Context, call apigen.GetWorkAttachmentCall) (none apigen.GetWorkAttachmentAnswer, _ error) {
	e, err := s.resolveReadable(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	m, err := s.q().GetEntityAttachmentMeta(ctx, store.GetEntityAttachmentMetaParams{ID: call.AttachmentID(), EntityID: e.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return none, noAttachment(call.AttachmentID())
	}
	if err != nil {
		return none, err
	}
	return apigen.GetWorkAttachment200(s.attachmentDto(ctx, e, store.ListEntityAttachmentsMetaRow(m), map[string]*string{})), nil
}

func (s Service) attachmentContent(ctx context.Context, qualifiedID, attachmentID string) (store.EntityAttachment, error) {
	e, err := s.resolveReadable(ctx, qualifiedID)
	if err != nil {
		return store.EntityAttachment{}, err
	}
	att, err := s.q().GetEntityAttachment(ctx, store.GetEntityAttachmentParams{ID: attachmentID, EntityID: e.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.EntityAttachment{}, noAttachment(attachmentID)
	}
	return att, err
}

func (s Service) deleteWorkAttachment(ctx context.Context, call apigen.DeleteWorkAttachmentCall) (none apigen.DeleteWorkAttachmentAnswer, _ error) {
	e, err := s.resolveReadable(ctx, call.QualifiedID())
	if err != nil {
		return none, err
	}
	c := caller.From(ctx)
	if err := access.RequireComment(c, e.ProjectID); err != nil {
		return none, err
	}
	m, err := s.q().GetEntityAttachmentMeta(ctx, store.GetEntityAttachmentMetaParams{ID: call.AttachmentID(), EntityID: e.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return none, noAttachment(call.AttachmentID())
	}
	if err != nil {
		return none, err
	}
	if !s.mayDeleteAttachment(ctx, c, e, m) {
		return none, forbidden("Only the attachment's uploader, the item's holder, qits:admin or qits:admin-agent may delete it.")
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.GetEntityForUpdate(ctx, e.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound(call.QualifiedID())
			}
			return err
		}
		isPage, err := q.IsDossierPageAttachment(ctx, call.AttachmentID())
		if err != nil {
			return err
		}
		if isPage {
			return app.Errorf(http.StatusConflict, "This attachment backs a dossier page; delete the dossier page instead.")
		}
		n, err := q.DeleteEntityAttachment(ctx, store.DeleteEntityAttachmentParams{ID: call.AttachmentID(), EntityID: e.ID})
		if err != nil {
			return err
		}
		if n == 0 {
			return noAttachment(call.AttachmentID())
		}
		return nil
	})
	if err != nil {
		return none, err
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	return apigen.DeleteWorkAttachment204(), nil
}

// checkAttachmentQuota enforces the per-item attachment count and total size limits.
// addCount is 1 when inserting a new attachment and 0 when replacing an existing one's bytes.
// addBytes is the net byte delta (may be negative when shrinking an existing attachment).
func checkAttachmentQuota(ctx context.Context, q *store.Queries, entityID string, addCount int, addBytes int64) error {
	usage, err := q.EntityAttachmentUsage(ctx, entityID)
	if err != nil {
		return err
	}
	if addCount > 0 && int(usage.Count)+addCount > AttachmentMaxItemCount {
		return app.Errorf(http.StatusRequestEntityTooLarge,
			"This work item already has %d attachments (limit %d).", usage.Count, AttachmentMaxItemCount)
	}
	if usage.TotalBytes+addBytes > AttachmentMaxItemBytes {
		return app.Errorf(http.StatusRequestEntityTooLarge,
			"Adding %d bytes would exceed this work item's 50 MiB attachment limit (%d bytes used of %d bytes).",
			addBytes, usage.TotalBytes, AttachmentMaxItemBytes)
	}
	return nil
}

// figureFilename builds a sanitized basename for an inlined dossier figure from its label and MIME type.
func figureFilename(label, mimeType string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range label {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			if !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
			continue
		}
		prevDash = false
		b.WriteRune(r)
	}
	stem := strings.TrimSpace(b.String())
	if runes := []rune(stem); len(runes) > 200 {
		stem = strings.TrimSpace(string(runes[:200]))
	}
	if stem == "" || stem == "." || stem == ".." {
		stem = "figure"
	}
	ext := ".bin"
	switch mimeType {
	case imagetype.PNG:
		ext = ".png"
	case imagetype.JPEG:
		ext = ".jpg"
	case imagetype.GIF:
		ext = ".gif"
	case imagetype.WebP:
		ext = ".webp"
	case "text/html":
		ext = ".html"
	}
	return stem + ext
}

func (s Service) mayDeleteAttachment(ctx context.Context, c caller.Caller, e store.Entity, m store.GetEntityAttachmentMetaRow) bool {
	if c.HasAny(caller.Admin, caller.AdminAgent) {
		return true
	}
	if me := c.Author(); me != "" && m.UploadedBy != nil && *m.UploadedBy == me {
		return true
	}
	_, err := s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	return err == nil
}

// resolveReadable resolves a work item and enforces project-bound read access,
// answering 404 for unknown items or items of another project.
func (s Service) resolveReadable(ctx context.Context, raw string) (store.Entity, error) {
	e, err := s.resolve(ctx, raw)
	if err != nil {
		return store.Entity{}, err
	}
	if access.RequireRead(caller.From(ctx), e.ProjectID) != nil {
		return store.Entity{}, notFound(raw)
	}
	return e, nil
}

func noAttachment(id string) error {
	return app.Errorf(http.StatusNotFound, "No such attachment: %s", id)
}

// attachmentsOf returns all attachment metadata rows for e, oldest first.
func (s Service) attachmentsOf(ctx context.Context, e store.Entity) ([]apigen.WorkAttachmentDto, error) {
	rows, err := s.q().ListEntityAttachmentsMeta(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	names := map[string]*string{}
	out := make([]apigen.WorkAttachmentDto, len(rows))
	for i, r := range rows {
		out[i] = s.attachmentDto(ctx, e, r, names)
	}
	return out, nil
}

// attachmentContentPath is the relative URL path where an attachment's bytes are served.
func attachmentContentPath(itemRef, attachmentID string) string {
	return "/projects/api/work/" + itemRef + "/attachments/" + attachmentID + "/content"
}

func (s Service) attachmentDto(ctx context.Context, e store.Entity, r store.ListEntityAttachmentsMetaRow, names map[string]*string) apigen.WorkAttachmentDto {
	ref := s.nameOf(ctx, e)
	path := attachmentContentPath(ref, r.ID)
	var uploadedByName *string
	if r.UploadedBy != nil {
		var ok bool
		if uploadedByName, ok = names[*r.UploadedBy]; !ok {
			uploadedByName = s.authorName(ctx, e.ProjectID, *r.UploadedBy)
			names[*r.UploadedBy] = uploadedByName
		}
	}
	return apigen.WorkAttachmentDto{
		ID:             r.ID,
		Filename:       r.Filename,
		MimeType:       r.MimeType,
		Size:           r.Size,
		Sha256:         r.Sha256,
		UploadedBy:     r.UploadedBy,
		UploadedByName: uploadedByName,
		CreatedAt:      events.Raw(r.CreatedAt),
		Large:          int(r.Size) > AttachmentLargeBytes,
		Path:           path,
		URL:            s.D.Config.PublicURL + path,
	}
}

func validateAttachmentFilename(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", badRequest("filename is required.")
	}
	if name == "." || name == ".." {
		return "", badRequest("filename must be a valid basename.")
	}
	if utf8.RuneCountInString(name) > 255 {
		return "", badRequest("filename must be at most 255 characters.")
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", badRequest("filename must be a single-line basename without path separators or control characters.")
		}
	}
	return name, nil
}

func decodeAttachmentData(raw string) ([]byte, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, badRequest("dataBase64 is required and must not be empty.")
	}
	data, ok := imagetype.Decode(raw)
	if !ok {
		return nil, badRequest("dataBase64 is not valid base64: standard alphabet, padding optional, no line breaks.")
	}
	if len(data) == 0 {
		return nil, badRequest("Attachment data must not be empty (0 bytes).")
	}
	if len(data) > AttachmentMaxBytes {
		return nil, app.Errorf(http.StatusRequestEntityTooLarge,
			"Attachment exceeds the 10 MiB per-file limit (%d bytes, limit %d bytes).", len(data), AttachmentMaxBytes)
	}
	return data, nil
}

var sniffedRaster = map[string]bool{
	imagetype.PNG:  true,
	imagetype.JPEG: true,
	imagetype.GIF:  true,
	imagetype.WebP: true,
}

func resolveAttachmentMimeType(data []byte, declared *string) (string, error) {
	if sniffed := imagetype.Sniff(data); sniffed != "" {
		return sniffed, nil
	}
	if declared != nil && strings.TrimSpace(*declared) != "" {
		mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(*declared))
		if err != nil {
			return "", badRequest(fmt.Sprintf("mimeType is not a valid MIME type: %q", *declared))
		}
		// Never trust a spoofed raster image MIME type when bytes did not sniff as raster.
		if !sniffedRaster[mediaType] {
			return mediaType, nil
		}
	}
	detected := http.DetectContentType(data)
	if mediaType, _, err := mime.ParseMediaType(detected); err == nil && mediaType != "" {
		return mediaType, nil
	}
	return "application/octet-stream", nil
}

// serveAttachment writes the attachment's bytes with safe headers:
// sniffed raster images serve inline under imagetype.SandboxCSP;
// all other types (including HTML, SVG, XHTML, JS) serve as sandboxed downloads.
func serveAttachment(w http.ResponseWriter, att store.EntityAttachment) {
	h := w.Header()
	h.Set("Content-Type", att.MimeType)
	h.Set("Content-Length", strconv.Itoa(len(att.Bytes)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", attachmentCacheControl)
	asciiName := asciiFallbackFilename(att.Filename)
	if imagetype.Sniff(att.Bytes) != "" {
		h.Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, asciiName))
		h.Set("Content-Security-Policy", imagetype.SandboxCSP)
	} else {
		h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiName, rfc5987Encode(att.Filename)))
		h.Set("Content-Security-Policy", attachmentDownloadCSP)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(att.Bytes)
}

func asciiFallbackFilename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "attachment"
	}
	return b.String()
}

func rfc5987Encode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '!' || c == '#' || c == '$' || c == '&' || c == '+' || c == '-' || c == '.' ||
			c == '^' || c == '_' || c == '`' || c == '|' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
