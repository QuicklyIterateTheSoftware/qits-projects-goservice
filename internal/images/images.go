// Package images is the image store (qits-5210): images an agent, a desk or a
// person uploads to a project, to link from a comment, a dossier page or a
// prompt by their URL. The type is read from the bytes (internal/imagetype);
// an image is kept until it is deleted or its project is.
package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// MaxBytes is the largest image the store takes, decoded: 5 MiB.
const MaxBytes = 5 * 1024 * 1024

// CacheControl is how long a browser may keep an image's bytes: five
// minutes, so that a deletion shows within them.
const CacheControl = "private, max-age=300"

// accepted are the types the store takes.
var accepted = map[string]bool{imagetype.PNG: true, imagetype.JPEG: true, imagetype.GIF: true, imagetype.WebP: true}

// Image is an image as the API answers it.
type Image = apigen.ImageDto

// Service is the image store.
type Service struct{ D *app.Deps }

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

// ContentPath is where an image's bytes are served.
func ContentPath(id string) string { return "/projects/api/images/" + id + "/content" }

// meta is an image's row without its bytes.
type meta = store.GetImageMetaRow

// imageOf is the answer of an image of the project with slug.
func (s Service) imageOf(m meta, slug string) Image {
	path := ContentPath(m.ID)
	url := s.D.Config.PublicURL + path
	return Image{ID: m.ID, ProjectID: m.ProjectID, ProjectSlug: slug, Label: m.Label, MimeType: m.MimeType, Size: m.Size,
		CreatedAt: events.Raw(m.CreatedAt), Path: path, URL: url, Markdown: Markdown(m.Label, url)}
}

// Markdown is the line that shows the image: ![label](url), "image" for a
// label that is absent. The label's backslashes and brackets are escaped and
// any line break is a space, so the alt text cannot end the link early.
func Markdown(label *string, url string) string {
	alt := "image"
	if label != nil && wording.Strip(*label) != "" {
		alt = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, "\r\n", " ", "\n", " ", "\r", " ").Replace(wording.Strip(*label))
	}
	return "![" + alt + "](" + url + ")"
}

func badRequest(format string, args ...any) error {
	return app.Errorf(http.StatusBadRequest, format, args...)
}

// read is the image's data, its type and its label, or the 400 or 413 of a
// body the store does not take: in this order the data, its size, its type and
// the label.
func read(req apigen.NewImage) (data []byte, mime string, label *string, err error) {
	if wording.Blank(&req.DataBase64) {
		return nil, "", nil, badRequest("The image carries no data.")
	}
	data, ok := imagetype.Decode(req.DataBase64)
	if !ok {
		return nil, "", nil, badRequest("The image data is not valid base64: the standard alphabet, padding optional, no line breaks.")
	}
	if len(data) > MaxBytes {
		return nil, "", nil, app.Errorf(http.StatusRequestEntityTooLarge,
			"The image is larger than 5 MiB (%d bytes): it has %d bytes.", MaxBytes, len(data))
	}
	if mime = imagetype.Sniff(data); !accepted[mime] {
		return nil, "", nil, badRequest("Only PNG, JPEG, GIF and WebP images can be stored; the type is read from the bytes, never from a name.")
	}
	if req.Label != nil && !wording.Blank(req.Label) {
		if strings.ContainsAny(*req.Label, "\r\n") {
			return nil, "", nil, badRequest("The label contains a line break; a label is one line.")
		}
		l := wording.Strip(*req.Label)
		label = &l
	}
	return data, mime, label, nil
}

// add stores an image for the project raw names.
func (s Service) add(ctx context.Context, rawProject string, req apigen.NewImage) (Image, error) {
	p, err := resolve.Project(ctx, s.q(), rawProject)
	if err != nil {
		return Image{}, err
	}
	c := caller.From(ctx)
	if err := access.RequireCreate(c, p.ID); err != nil {
		return Image{}, err
	}
	data, mime, label, err := read(req)
	if err != nil {
		return Image{}, err
	}
	sum := sha256.Sum256(data)
	var by *string
	if a := c.Author(); a != "" {
		by = &a
	}
	row := store.InsertImageParams{ID: ids.New().String(), ProjectID: p.ID, Label: label, MimeType: mime,
		Size: int32(len(data)), Sha256: hex.EncodeToString(sum[:]), Bytes: data, UploadedBy: by, CreatedAt: s.D.Clock()}
	if err := s.q().InsertImage(ctx, row); err != nil {
		return Image{}, err
	}
	return s.imageOf(meta{ID: row.ID, ProjectID: row.ProjectID, Label: row.Label, MimeType: row.MimeType, Size: row.Size,
		Sha256: row.Sha256, UploadedBy: row.UploadedBy, CreatedAt: row.CreatedAt}, p.Slug), nil
}

func noImage(id string) error { return app.Errorf(http.StatusNotFound, "No such image: %s", id) }

// sees: the caller may read an image of the project. A caller bound to
// another project (an agent's, a desk's token) does not, and is told nothing
// of the image: the 404 of an unknown id. An agent without the project claim
// reads the images of every project.
func sees(c caller.Caller, projectID string) bool { return access.RequireRead(c, projectID) == nil }

// meta is the image id names, as the caller may see it.
func (s Service) meta(ctx context.Context, id string) (meta, error) {
	m, err := s.q().GetImageMeta(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !sees(caller.From(ctx), m.ProjectID)) {
		return meta{}, noImage(id)
	}
	return m, err
}

func (s Service) get(ctx context.Context, id string) (Image, error) {
	m, err := s.meta(ctx, id)
	if err != nil {
		return Image{}, err
	}
	return s.imageOf(m, resolve.SlugOf(ctx, s.q(), m.ProjectID)), nil
}

func (s Service) content(ctx context.Context, id string) (store.Image, error) {
	img, err := s.q().GetImage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !sees(caller.From(ctx), img.ProjectID)) {
		return store.Image{}, noImage(id)
	}
	return img, err
}

// mayDelete: the image's uploader, by the name a comment's author is, and
// qits:admin and qits:admin-agent delete an image.
func mayDelete(c caller.Caller, m meta) bool {
	if c.HasAny(caller.Admin, caller.AdminAgent) {
		return true
	}
	me := c.Author()
	return me != "" && m.UploadedBy != nil && *m.UploadedBy == me
}

func (s Service) delete(ctx context.Context, id string) error {
	m, err := s.meta(ctx, id)
	if err != nil {
		return err
	}
	if !mayDelete(caller.From(ctx), m) {
		return app.Errorf(http.StatusForbidden, "Only the image's uploader, qits:admin or qits:admin-agent may delete it.")
	}
	n, err := s.q().DeleteImage(ctx, id)
	if err == nil && n == 0 {
		return noImage(id)
	}
	return err
}

// serve writes an image's bytes under its own type, sandboxed as a dossier
// figure is, inline and cached privately for CacheControl.
func serve(w http.ResponseWriter, img store.Image) {
	h := w.Header()
	h.Set("Content-Type", img.MimeType)
	h.Set("Content-Length", strconv.Itoa(len(img.Bytes)))
	h.Set("Content-Security-Policy", imagetype.SandboxCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "inline")
	h.Set("Cache-Control", CacheControl)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img.Bytes)
}
