package work

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// The wire slots of the registry's properties (Java EntityWireProperties).

// slot is one property's wire name (the property's own when ""), whether a patch may clear it, and its
// schema.
type slot struct {
	prop      apigen.EntityProperty
	wire      string
	clearable bool
	schema    *ojson.Map
}

// The names a door takes beside the registry's properties.
const (
	wireProject    = "project"
	wireParent     = "parent"
	wireMembership = "membership"
	wireInspiredBy = "inspiredBy"
	wireOutcome    = "outcome"
	wirePriority   = "priority"
	wireTags       = "tags"
	wireNeeds      = "needs"
	wireDependsOn  = "dependsOn"
	wireErrorIssue = "errorIssue"
	wireRelatedTo  = "relatedTo"
	wireAssignee   = "assignee"
	// The assignee by id: both or neither.
	wireAssigneeType = "assigneeType"
	wireAssigneeID   = "assigneeId"
	// Who the writer says holds it now, by name or by id (splitExpected).
	wireExpectedName = "expectedAssignee"
	wireExpectedID   = "expectedAssigneeId"
)

const dependsOnRetired = `dependsOn is retired: name what this waits for in needs, e.g. "needs":[{"item":"qits-12","status":"VERIFIED"}]`

// The acceptance criteria's item rule (Java AcceptanceCriteria).
const (
	criteriaPattern = `^(?=.*\S)(?![^.]*\.[^.]*\.)(?!(?:\S*\s){20})[^\n\r]*$`
	criteriaRules   = "Each item is one line of Markdown: not blank, no line break, at most one '.', and fewer than 20 whitespace characters."
)

const errorIssuePattern = "^[0-9a-f]{32}$"

var errorIssueShape = regexp.MustCompile(errorIssuePattern)

// wireName is a property's camelCase name: TICKET_TYPE is ticketType.
func wireName(p apigen.EntityProperty) string {
	words := strings.Split(strings.ToLower(p.String()), "_")
	for i := 1; i < len(words); i++ {
		words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
	}
	return strings.Join(words, "")
}

func textSchema(description string) *ojson.Map {
	return ojson.New().Set("type", "string").Set("description", description)
}

func nonBlankSchema(description string) *ojson.Map {
	return textSchema(description).Set("pattern", `\S`)
}

func oneOfSchema(description string, words []string) *ojson.Map {
	return textSchema(description).Set("enum", slices.Clone(words))
}

func dateTimeSchema(description string) *ojson.Map {
	return textSchema(description).Set("format", "date-time")
}

var slots = []slot{
	{apigen.EntityPropertyTitle, "", false, nonBlankSchema("The label.")},
	{apigen.EntityPropertyDescription, "", true, textSchema("The long-form Markdown body.").Set("maxLength", lifecycle.DescriptionLimit)},
	{apigen.EntityPropertyStatus, "", true, oneOfSchema("The lifecycle status.", lifecycle.Lifecycle)},
	{apigen.EntityPropertyTicketType, "", false, oneOfSchema("A ticket's kind.", lifecycle.TicketTypes)},
	{apigen.EntityPropertyImpetus, "", true, nonBlankSchema("Why a ticket came about, in the reporter's words; usually one sentence.").Set("maxLength", lifecycle.ImpetusLimit)},
	{apigen.EntityPropertyAssignee, "", true, textSchema("Who holds it: the name of a user or of a live agent, of the item's project first and else of any." +
		" A name both have is written user:<name> or agent:<name>.")},
	{apigen.EntityPropertyAssignee, wireAssigneeType, true, oneOfSchema("What assigneeId is the id of. Stated with assigneeId, never alone.", assignees.Types)},
	{apigen.EntityPropertyAssignee, wireAssigneeID, true, textSchema("Who holds it, by id instead of by name: a user's subject at qits-idp, or an" +
		" agent's id at qits-workspaces.")},
	{apigen.EntityPropertySupersededBy, "", true, textSchema("The id of the item a DROPPED entity names as what answers for it: the duplicate it" +
		" repeats, the item whose change resolved it, or the successor that replaced it." +
		" Required with outcome DUPLICATE, RESOLVED_ELSEWHERE or SUPERSEDED, refused with" +
		" the other three; an item of any project, never the entity itself.")},
	{apigen.EntityPropertyRepositoryID, "", false, nonBlankSchema("The one repository a task works in, by its name or its id; it must be in the task's project.")},
	{apigen.EntityPropertyImplementedAt, "", true, dateTimeSchema("The implemented marker, an ISO-8601 instant. Moves only while the owning epic is" +
		" READY_FOR_DEV or IMPLEMENTING.")},
	{apigen.EntityPropertyImplementingAt, "", false, dateTimeSchema("The implementing marker, an ISO-8601 instant: when the implementation was started." +
		" Moves only while the owning epic is READY_FOR_DEV or IMPLEMENTING; history once" +
		" implementedAt is set, so it is never cleared.")},
	{apigen.EntityPropertyAcceptanceCriteria, "", true, ojson.New().Set("type", "array").
		Set("description", "What the work is accepted against, in order: short Markdown statements. The whole list"+
			" is written at once; an empty list (or null on a patch) clears it. Frozen from"+
			" READY_FOR_DEV on: restating the same list passes, a changed one is a 409.").
		Set("items", ojson.New().Set("type", "string").Set("description", criteriaRules).Set("pattern", criteriaPattern))},
	{apigen.EntityPropertyRelatedTo, "", true, textSchema("The one work item, of any project, an issue relates to, by qualified id or id.")},
}

func init() {
	for i := range slots {
		if slots[i].wire == "" {
			slots[i].wire = wireName(slots[i].prop)
		}
	}
}

// slotByWire is the slot named name on the wire.
func slotByWire(name string) (slot, bool) {
	for _, s := range slots {
		if s.wire == name {
			return s, true
		}
	}
	return slot{}, false
}

// isMove: the properties a patch never writes (status, supersededBy).
func isMove(p apigen.EntityProperty) bool {
	return p == apigen.EntityPropertyStatus || p == apigen.EntityPropertySupersededBy
}

func outcomeSchema() *ojson.Map {
	return oneOfSchema("Why a DROPPED entity was closed: DUPLICATE, RESOLVED_ELSEWHERE or SUPERSEDED (naming the"+
		" item in supersededBy), OBSOLETE, INVALID or WONT_DO (naming none). Stated with"+
		" status DROPPED alone, which requires one — except on a row already DROPPED with"+
		" none, from before outcomes were recorded.", lifecycle.Outcomes)
}

func prioritySchema() *ojson.Map {
	return ojson.New().Set("type", "integer").Set("description",
		"The ranking among siblings (a project's roots, issues excluded, or the children of one"+
			" parent): higher sorts first; 0 by default, so a negative priority sorts below"+
			" unranked work; then by number. Editable at every status but DONE and DROPPED, which"+
			" answer 409; null writes 0.")
}

func tagsSchema() *ojson.Map {
	return ojson.New().Set("type", "array").
		Set("items", ojson.New().Set("type", "string").Set("enum", lifecycle.Tags)).
		Set("description", "The work's tags, the whole set: RESERVED_FOR_HUMAN — the work cannot be completed by an"+
			" agent and a person has to do it (say why in the description); no agent"+
			" works on it. CONDITION — a condition other work waits for, not work of its"+
			" own (say what closes it in the description); no agent works on it, and a"+
			" person or an agent moves its status. Editable at every status, outside every scope"+
			" freeze; an empty array or null clears them.")
}

func needsSchema() *ojson.Map {
	text := func(description string) *ojson.Map {
		return ojson.New().Set("type", "string").Set("pattern", `\S`).Set("description", description)
	}
	// One flat object with exactly two required members, as it was when a need
	// was an item only: the released qits CLIs bind that shape in their pact,
	// though they only print it. Its description says what holds for the other
	// kinds. From qits-5194 on the CLI's pact leaves items out, so once no
	// deployed or rollback CLI is older, required can say it.
	properties := ojson.New().
		Set(needItem, text("The needed work item, of any project — an epic, a ticket, a feature, a task or an issue — by"+
			" qualified id or UUID; never the item itself.")).
		Set(needStatus, ojson.New().Set("type", "string").Set("enum", lifecycle.Needable).Set("description",
			"The status the needed item must reach: met once it is at or past it on the walk; a"+
				" DROPPED need is met by DROPPED alone. An issue is needed at RESOLVED.")).
		Set(needRequest, text("A release request, of any project, by qualified id (qits-ci-service-rr-12) or UUID: met once"+
			" it is FINALIZED.")).
		Set(needRepository, text("The repository of a needed branch, by name or id.")).
		Set(needBranch, text("A branch, by its whole name: met once it is live, in whichever release request. It need not be"+
			" pushed or in a release request yet.")).
		Set(needProject, text("The project of the needed branch's repository, by slug or id; this item's when left out.")).
		Set(needAt, ojson.New().Set("type", "string").Set("format", "date-time").Set("description",
			"A date and time in RFC 3339 with its zone, so ending in Z or an offset like +01:00: met once it has passed."))
	return ojson.New().Set("type", "array").
		Set("items", ojson.New().Set("type", "object").
			Set("description", "Of one kind. required names the members of a work item; an entry of another kind has none of"+
				" them, but releaseRequest alone, repository and branch (and project), or at alone.").
			Set("properties", properties).Set("required", []string{needItem, needStatus}).Set("additionalProperties", false)).
		Set("description",
			"What this work waits for, the whole list, each entry of one kind: a work item of any project and"+
				" the status it must reach (item, status), a release request (releaseRequest), a branch (repository,"+
				" branch, project) or a date (at). The desk and the queue hold the item at"+
				" REFINED and READY_FOR_DEV while a need is OPEN, and its holder is told when the last open one is"+
				" met or can no longer be met. A need that can no longer be met (an OBSOLETE issue, a DROPPED item"+
				" needed at another status, a withdrawn or obsolete release request, or a withdrawn or dropped branch)"+
				" does not count as met (so it still holds a VERIFIED release and counts in unmetNeeds) but no longer"+
				" holds the item out of the queue. Editable at every status, outside"+
				" every scope freeze; an empty array or null clears them. A need may not name the"+
				" item itself, the same thing twice, or close a cycle.")
}

func errorIssueSchema() *ojson.Map {
	return ojson.New().Set("type", "string").Set("description",
		"The qits-observability error issue this ticket was made from: its fingerprint, 32"+
			" lower-case hex digits. Not checked against qits-observability; one error issue may"+
			" have any number of tickets. A ticket's alone.").
		Set("pattern", errorIssuePattern)
}

func referenceSchema(description string) *ojson.Map {
	return ojson.New().Set("type", "string").Set("pattern", `\S`).Set("description", description)
}

func inspiredBySchema() *ojson.Map {
	return referenceSchema("The idea this work was inspired by: the id or the logical id (<project slug>-i-<n>)" +
		" of an idea of the same project (GET /projects/api/ideas). An archived idea may be named.")
}

// setExpected adds the expected assignee to a write's properties. It is no
// property of the item: it is stated beside the assignee.
func setExpected(spec lifecycle.Spec, props *ojson.Map) {
	if !spec.Permits(apigen.EntityPropertyAssignee) {
		return
	}
	props.Set(wireExpectedName, nullable(textSchema("Who holds it now, by name, as its writer knows it; user:<name> and agent:<name> say"+
		" which of the two. For a holder without an id; else state expectedAssigneeId. Null is nobody.")))
	props.Set(wireExpectedID, nullable(textSchema("Who holds it now, by id, as its writer knows it; null is nobody. A write that changes"+
		" the assignee is a 409 when somebody else holds the item. To take an item from its holder, state them here or send the query parameter overwriteAssignee=true.")))
}

func nullable(fragment *ojson.Map) *ojson.Map {
	out := fragment.Clone()
	t, _ := fragment.Get("type")
	out.Set("type", []any{t, "null"})
	if words, ok := fragment.Get("enum"); ok {
		withNull := []any{}
		for _, w := range words.([]string) {
			withNull = append(withNull, w)
		}
		out.Set("enum", append(withNull, nil))
	}
	return out
}

func parentDescription(archetype string) string {
	parent := lifecycle.ParentKind(archetype)
	named := "its parent"
	if parent != "" {
		named = lifecycle.Article(parent) + " " + parent
	}
	return "The id of " + named + " — its UUID or its qualified id (<projectSlug>-<n>)."
}

func writable(spec lifecycle.Spec) []slot {
	var out []slot
	for _, s := range slots {
		if spec.Permits(s.prop) {
			out = append(out, s)
		}
	}
	return out
}

func document(archetype, door, description string, properties *ojson.Map, required []string, minProperties int) *ojson.Map {
	doc := ojson.New().
		Set("$schema", "https://json-schema.org/draft/2020-12/schema").
		Set("title", archetype+" "+door).
		Set("description", description).
		Set("type", "object").
		Set("properties", properties).
		Set("required", append([]string{}, required...))
	if minProperties > 0 {
		doc.Set("minProperties", minProperties)
	}
	return doc.Set("additionalProperties", false)
}

// Schema is the JSON schema of one archetype's door (Java EntitySchemas.of).
func Schema(archetype, door string) *ojson.Map {
	switch door {
	case apigen.GetWorkArchetypeSchemaDoorUpdate.String():
		return updateSchema(archetype)
	case apigen.GetWorkArchetypeSchemaDoorTransition.String():
		return transitionSchema(archetype)
	}
	return createSchema(archetype)
}

var notAtCreate = []apigen.EntityProperty{apigen.EntityPropertyStatus, apigen.EntityPropertySupersededBy, apigen.EntityPropertyImplementedAt, apigen.EntityPropertyImplementingAt}

func slotSchema(archetype string, s slot) *ojson.Map {
	if archetype == apigen.ArchetypeIssue.String() && s.prop == apigen.EntityPropertyDescription {
		return s.schema.Clone().Set("maxLength", lifecycle.IssueDescriptionLimit)
	}
	return s.schema
}

func createSchema(archetype string) *ojson.Map {
	spec := lifecycle.SpecOf(archetype)
	props := ojson.New()
	var required []string
	for _, s := range writable(spec) {
		if slices.Contains(notAtCreate, s.prop) {
			continue
		}
		props.Set(s.wire, slotSchema(archetype, s))
		if slices.Contains(spec.RequiredAtCreate, s.prop) {
			required = append(required, s.wire)
		}
	}
	if spec.MayBeRoot {
		props.Set(wireProject, referenceSchema("The project the new "+archetype+" goes in: its slug, its name or its id."))
		required = append(required, wireProject)
	}
	if spec.Depth > 0 {
		props.Set(wireParent, referenceSchema(parentDescription(archetype)))
		required = append(required, wireParent)
	}
	if archetype != apigen.ArchetypeIssue.String() {
		props.Set(wireInspiredBy, inspiredBySchema())
	}
	props.Set(wireTags, tagsSchema())
	if lifecycle.HasNeeds(archetype) {
		props.Set(wireNeeds, needsSchema())
	}
	if lifecycle.HasErrorIssue(archetype) {
		props.Set(wireErrorIssue, errorIssueSchema())
	}
	return document(archetype, apigen.GetWorkArchetypeSchemaDoorCreate.String(),
		`The body of POST /projects/api/work, less its archetype ("archetype": "`+archetype+
			`" is added beside these). The status is minted `+lifecycle.Initial(archetype)+" by the writer.",
		props, required, 0)
}

func updateSchema(archetype string) *ojson.Map {
	spec := lifecycle.SpecOf(archetype)
	props := ojson.New()
	for _, s := range writable(spec) {
		if isMove(s.prop) {
			continue
		}
		sch := slotSchema(archetype, s)
		if s.clearable {
			props.Set(s.wire, nullable(sch))
		} else {
			props.Set(s.wire, sch)
		}
	}
	setExpected(spec, props)
	if archetype != apigen.ArchetypeIssue.String() {
		props.Set(wireInspiredBy, nullable(inspiredBySchema()))
		props.Set(wirePriority, nullable(prioritySchema()))
	}
	props.Set(wireTags, nullable(tagsSchema()))
	if lifecycle.HasNeeds(archetype) {
		props.Set(wireNeeds, nullable(needsSchema()))
	}
	if lifecycle.HasErrorIssue(archetype) {
		props.Set(wireErrorIssue, nullable(errorIssueSchema()))
	}
	return document(archetype, apigen.GetWorkArchetypeSchemaDoorUpdate.String(),
		"A JSON merge patch (RFC 7396) of one "+archetype+
			", sent to PATCH /projects/api/work/{qualifiedId}: an absent property is left"+
			" unchanged, null clears it. The status is moved through POST"+
			" /projects/api/work/{qualifiedId}/status.",
		props, nil, 1)
}

func transitionSchema(archetype string) *ojson.Map {
	spec := lifecycle.SpecOf(archetype)
	onTransition := lifecycle.RequiredOnTransition(archetype)
	props := ojson.New()
	var required []string
	for _, s := range writable(spec) {
		if s.prop == apigen.EntityPropertyImplementingAt {
			continue
		}
		props.Set(s.wire, slotSchema(archetype, s))
		if slices.Contains(onTransition, s.prop) {
			required = append(required, s.wire)
		}
	}
	if len(spec.LegalStatuses) > 0 {
		if !spec.Permits(apigen.EntityPropertySupersededBy) {
			s, _ := slotByWire("supersededBy")
			props.Set(s.wire, s.schema)
		}
		props.Set(wireOutcome, outcomeSchema())
	}
	setExpected(spec, props)
	props.Set(wireMembership, membershipSchema(archetype))
	if !spec.MayBeRoot {
		required = append(required, wireMembership)
	}
	return document(archetype, apigen.GetWorkArchetypeSchemaDoorTransition.String(),
		"The full post-state of one row turned into a "+archetype+
			", one entry of POST /projects/api/work/transition (keyed by the row's id, with"+
			` "archetype": "`+archetype+`" beside these). An absent property is CLEARED, and an absent membership means a`+
			" root.",
		props, required, 0)
}

func membershipSchema(archetype string) *ojson.Map {
	spec := lifecycle.SpecOf(archetype)
	parent := ojson.New()
	schema := ojson.New().Set("type", "object")
	if spec.MayBeRoot {
		parent.Set("type", "null").Set("description", "A "+archetype+" is a root: it has no parent.")
		schema.Set("description", "Where the row hangs. A "+archetype+" is a root, so this may be left out.")
	} else {
		pk := lifecycle.ParentKind(archetype)
		parent.Set("type", "string").Set("pattern", `\S`).
			Set("description", "The id of "+lifecycle.Article(pk)+" "+pk+" (its UUID).")
		schema.Set("description", "Where the row hangs: its parent, and its place among siblings.")
	}
	position := ojson.New().Set("type", "integer").Set("minimum", 0).
		Set("description", "Zero-based place among the parent's children; absent appends it last.")
	required := []string{}
	if !spec.MayBeRoot {
		required = []string{wireParent}
	}
	return schema.Set("properties", ojson.New().Set(wireParent, parent).Set("position", position)).
		Set("required", required).Set("additionalProperties", false)
}

// createRefusals are Java EntitySchemas.createRefusals: each body member
// (but archetype) against the create schema, then each required name the
// body leaves out or null.
func createRefusals(archetype string, body ojson.Object) []string {
	schema := createSchema(archetype)
	pv, _ := schema.Get("properties")
	props := pv.(*ojson.Map)
	rv, _ := schema.Get("required")
	var out []string
	for _, m := range body {
		if m.Name == "archetype" {
			continue
		}
		p, ok := props.Get(m.Name)
		if !ok {
			out = append(out, whyNotAtCreate(archetype, m.Name))
			continue
		}
		if why := valueRefusal(m.Name, p.(*ojson.Map), m.Value); why != "" {
			out = append(out, why)
		}
	}
	for _, name := range rv.([]string) {
		v, ok := body.Get(name)
		if !ok || ojson.Kind(v) == "null" {
			out = append(out, name+" is required")
		}
	}
	return out
}

var nonBlank = regexp.MustCompile(`\S`)

func valueRefusal(name string, property *ojson.Map, v json.RawMessage) string {
	if ojson.Kind(v) == "null" {
		return ""
	}
	switch name {
	case wireTags:
		return tagsRefusal(v)
	case wireNeeds:
		return strings.Join(needsShapeRefusals(v), "; ")
	}
	if t, _ := property.Get("type"); t == "array" {
		return listRefusal(name, v)
	}
	if name == wireErrorIssue {
		return errorIssueRefusal(v)
	}
	text, ok := ojson.Text(v)
	if !ok {
		return name + " must be a string"
	}
	if words, ok := property.Get("enum"); ok && !slices.Contains(words.([]string), text) {
		return name + " must be one of [" + strings.Join(words.([]string), ", ") + "]: " + text
	}
	if _, ok := property.Get("pattern"); ok && !nonBlank.MatchString(text) {
		return name + " must not be blank"
	}
	if f, _ := property.Get("format"); f == "date-time" {
		if _, err := parseInstant(text); err != nil {
			return name + " must be an ISO-8601 instant: " + text
		}
	}
	return ""
}

// parseInstant reads an ISO-8601 instant as Java Instant.parse does: UTC
// with a Z (or an offset).
func parseInstant(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !strings.ContainsAny(s[10:], "Zz+-") {
		return time.Time{}, fmt.Errorf("not an instant: %s", s)
	}
	return t.UTC(), nil
}

// strings reads a JSON array of strings; ok is false for anything else.
func stringItems(v json.RawMessage) ([]string, bool) {
	items, ok := ojson.Items(v)
	if !ok {
		return nil, false
	}
	out := []string{}
	for _, it := range items {
		s, ok := ojson.Text(it)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func listRefusal(name string, v json.RawMessage) string {
	items, ok := stringItems(v)
	if !ok {
		return name + " must be an array of strings"
	}
	return strings.Join(criteriaRefusals(name, items), "; ")
}

// criterionRefusal is why one acceptance criterion is refused; "" for none.
func criterionRefusal(item string) string { return wording.LineRefusal(item, "criterion") }

func criteriaRefusals(field string, items []string) []string {
	var out []string
	for i, it := range items {
		if why := criterionRefusal(it); why != "" {
			out = append(out, fmt.Sprintf("%s[%d] %s", field, i, why))
		}
	}
	return out
}

func whyNotAtCreate(archetype, name string) string {
	spec := lifecycle.SpecOf(archetype)
	switch name {
	case wireProject:
		return "project is not taken: a " + archetype + " is never a root — name its parent (" + parentDescription(archetype) + ")"
	case wireParent:
		return "parent is not taken: a " + archetype + " is a root — name its project"
	case wireDependsOn:
		return dependsOnRetired
	case wireNeeds:
		return needsNotPermitted(archetype)
	case wireErrorIssue:
		return errorIssueNotPermitted(archetype)
	case "slug", "createdBy":
		return name + " is server-owned and never written"
	case wirePriority:
		return name + " is not written at create: a new item starts at 0; rank it through PATCH" +
			" /projects/api/work/{qualifiedId} or PUT /projects/api/work/{qualifiedId}/priority"
	case wireOutcome:
		return name + " is not written at create: it is stated with a move into DROPPED, through POST" +
			" /projects/api/work/{qualifiedId}/status"
	}
	s, ok := slotByWire(name)
	if !ok {
		return "unknown property: " + name
	}
	if !spec.Permits(s.prop) {
		return lifecycle.NotPermitted(archetype, s.prop)
	}
	switch s.prop {
	case apigen.EntityPropertyStatus:
		return "status is not written at create: a new " + archetype +
			" is REPORTED, and moves through POST /projects/api/work/{qualifiedId}/status"
	case apigen.EntityPropertySupersededBy:
		return name + " is not written at create: it is stated with a move into DROPPED, through POST" +
			" /projects/api/work/{qualifiedId}/status"
	}
	// IMPLEMENTED_AT and IMPLEMENTING_AT: the rest are in the schema.
	return name + " is not written at create: the marker moves only while the epic is READY_FOR_DEV" +
		" or IMPLEMENTING, and a create needs it REPORTED"
}

func priorityRefusal(v json.RawMessage) string {
	if ojson.Kind(v) == "null" {
		return ""
	}
	var n json.Number
	if ojson.Kind(v) == "number" && json.Unmarshal(v, &n) == nil {
		if i, err := n.Int64(); err == nil && i >= -1<<31 && i < 1<<31 && !strings.ContainsAny(string(n), ".eE") {
			return ""
		}
	}
	return wirePriority + " must be an integer, or null for 0"
}

func tagsRefusal(v json.RawMessage) string {
	if ojson.Kind(v) == "null" {
		return ""
	}
	legal := strings.Join(lifecycle.Tags, ", ")
	items, ok := ojson.Items(v)
	if !ok {
		return wireTags + " must be an array of tags (" + legal + "), or null"
	}
	var unknown []string
	for _, it := range items {
		s, ok := ojson.Text(it)
		if !ok {
			unknown = append(unknown, ojson.Compact(it))
		} else if !slices.Contains(lifecycle.Tags, s) {
			unknown = append(unknown, s)
		}
	}
	if len(unknown) == 0 {
		return ""
	}
	plural := "s"
	if len(unknown) == 1 {
		plural = ""
	}
	return "Unknown tag" + plural + ": " + strings.Join(unknown, ", ") + " — tags must be one of " + legal
}

func needsNotPermitted(archetype string) string { return "a " + archetype + " has no " + wireNeeds }

func needsShapeRefusals(v json.RawMessage) []string {
	if ojson.Kind(v) == "null" || ojson.Kind(v) == "" {
		return nil
	}
	items, ok := ojson.Items(v)
	if !ok {
		return []string{wireNeeds + " must be an array of needs, such as {item, status}, or null"}
	}
	var out []string
	for i, it := range items {
		members, err := ojson.Members(it)
		if err != nil {
			out = append(out, fmt.Sprintf("%s[%d] must be an object {item, status}", wireNeeds, i))
			continue
		}
		out = append(out, needShapeRefusals(fmt.Sprintf("%s[%d]", wireNeeds, i), members)...)
	}
	return out
}

// needEntry is one stated need, as sent.
type needEntry struct {
	item, status *string
	// outside is set for one that is no item.
	outside *outsideEntry
}

// needEntries reads a well-shaped needs value; nil for an absent one, empty
// for null.
func needEntries(v json.RawMessage, present bool) []needEntry {
	if !present {
		return nil
	}
	out := []needEntry{}
	items, _ := ojson.Items(v)
	for _, it := range items {
		o, _ := ojson.Members(it)
		e := needEntry{outside: outsideEntryOf(o)}
		if raw, ok := o.Get("item"); ok {
			e.item = word(raw)
		}
		if raw, ok := o.Get("status"); ok {
			e.status = word(raw)
		}
		out = append(out, e)
	}
	return out
}

func word(v json.RawMessage) *string {
	if k := ojson.Kind(v); k == "null" || k == "" {
		return nil
	}
	if s, ok := ojson.Text(v); ok {
		return &s
	}
	s := ojson.Compact(v)
	return &s
}

// tagsOf reads a valid tags value: nil when absent, empty for null.
func tagsOf(v json.RawMessage, present bool) []string {
	if !present {
		return nil
	}
	out, _ := stringItems(v)
	if out == nil {
		out = []string{}
	}
	return lifecycle.OrderTags(out)
}

func errorIssueRefusal(v json.RawMessage) string {
	if ojson.Kind(v) == "null" {
		return ""
	}
	s, ok := ojson.Text(v)
	if !ok {
		return wireErrorIssue + " must be a string, or null to clear it"
	}
	if !errorIssueShape.MatchString(s) {
		return errorIssueMalformed(s)
	}
	return ""
}

func errorIssueMalformed(s string) string {
	return wireErrorIssue + " must be an error issue's fingerprint, 32 lower-case hex digits: " + s
}

func errorIssueNotPermitted(archetype string) string {
	return wireErrorIssue + " is a ticket's alone: a " + archetype + " is made from no error issue"
}

func inspiredByRefusal(v json.RawMessage) string {
	if ojson.Kind(v) == "null" {
		return ""
	}
	s, ok := ojson.Text(v)
	if !ok || strings.TrimSpace(s) == "" {
		return wireInspiredBy + " must be an idea id, or null to clear it"
	}
	return ""
}
