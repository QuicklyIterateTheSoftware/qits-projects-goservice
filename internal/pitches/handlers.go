package pitches

import (
	"context"
	"encoding/json"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

const prefix = "/projects/api"

func (s Service) listPitches(ctx context.Context, call apigen.ListPitchesCall) (none apigen.ListPitchesAnswer, _ error) {
	f := Filter{Agent: trimmed(call.Agent()), Repository: trimmed(call.Repository()), Route: trimmed(call.Route()),
		Screenshot: trimmed(call.Screenshot()), Archived: strings.EqualFold(enum.Or(app.QueryText(ctx, "archived")), "true")}
	list, err := s.list(ctx, caller.From(ctx), call.Project(), f)
	if err != nil {
		return none, err
	}
	return apigen.ListPitches200(apigen.PitchList{Pitches: list}), nil
}

func (s Service) getPitch(ctx context.Context, call apigen.GetPitchCall) (none apigen.GetPitchAnswer, _ error) {
	c := caller.From(ctx)
	p, err := s.readable(ctx, c, call.ID())
	if err != nil {
		return none, err
	}
	out, err := s.detail(ctx, p)
	if err != nil {
		return none, err
	}
	return apigen.GetPitch200(out), nil
}

func (s Service) getPitchVersion(ctx context.Context, call apigen.GetPitchVersionCall) (none apigen.GetPitchVersionAnswer, _ error) {
	out, err := s.version(ctx, caller.From(ctx), call.ID(), call.Number())
	if err != nil {
		return none, err
	}
	return apigen.GetPitchVersion200(out), nil
}

func (s Service) createPitch(ctx context.Context, call apigen.CreatePitchCall) (none apigen.CreatePitchAnswer, _ error) {
	body, err := readBody(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.create(ctx, caller.From(ctx), body)
	if err != nil {
		return none, err
	}
	return apigen.CreatePitch201(out), nil
}

func (s Service) addPitchVersion(ctx context.Context, call apigen.AddPitchVersionCall) (none apigen.AddPitchVersionAnswer, _ error) {
	body, err := readBody(call.Body)
	if err != nil {
		return none, err
	}
	out, err := s.addVersion(ctx, caller.From(ctx), call.ID(), body)
	if err != nil {
		return none, err
	}
	return apigen.AddPitchVersion201(out), nil
}

func (s Service) archivePitch(ctx context.Context, call apigen.ArchivePitchCall) (none apigen.ArchivePitchAnswer, _ error) {
	out, err := s.archive(ctx, caller.From(ctx), call.ID())
	if err != nil {
		return none, err
	}
	return apigen.ArchivePitch200(out), nil
}

// trimmed is v trimmed, nil when blank (Java blankToNull).
func trimmed(v string) *string {
	t := strings.TrimSpace(v)
	if t == "" {
		return nil
	}
	return &t
}

// readBody reads the body's members; nil for an absent body, a 400 for one
// that is no object of scalars.
func readBody(read func(limit int64) (json.RawMessage, error)) (map[string]*string, error) {
	raw, err := app.RawBody(read)
	if err != nil {
		return nil, err
	}
	out, err := ojson.Fields(raw)
	if err != nil {
		return nil, badRequest("The body is not a JSON object of strings.")
	}
	return out, nil
}
