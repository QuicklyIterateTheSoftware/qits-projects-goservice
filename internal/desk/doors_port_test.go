package desk_test

import "testing"

// Java DeskAdminRightsDoor.theDeskAdminManagesOnlyItsOwnProjectsContainer and
// theDesksDoorsBindADeskAdminWithoutTheDeskRoleAndAnAgentsRead: every desk
// door refuses a desk-admin of another project with the binding's 403, and
// never refuses it on its own project. Java
// DeskCoordinatorRightsDoor.theDeskNeverChangesItsOwnRights: the delivery
// desk (qits:desk without qits:desk-admin) may neither prompt the front desk
// it runs in nor remove its container, its own project included.
func TestTheDeskDoorsOfADeskAdminAndOfTheDesk(t *testing.T) {
	f := setup(t)
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	deskAdmin := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-da-" + project, "project": project}, "qits:agent", "qits:desk-admin")
	}
	doors := []struct{ method, path string }{
		{"POST", "/agent-container/ensure"}, {"POST", "/agent-container/stop"}, {"GET", "/agent-container"},
		{"POST", "/front-desk/prompt"}, {"GET", "/front-desk/last-answer"}, {"GET", "/agents"},
		{"POST", "/agents/ui-builder/start"}, {"POST", "/agents/ui-builder/prompt"}, {"GET", "/agents/ui-builder/last-answer"},
		{"DELETE", "/agent-container"},
	}
	for _, d := range doors {
		if code, _ := f.call(d.method, "/projects/p-alpha"+d.path, deskAdmin("p-beta"), map[string]any{"text": "hello"}); code != 403 {
			t.Error("another project's", d, code)
		}
		if code, _ := f.call(d.method, "/projects/p-alpha"+d.path, deskAdmin("p-alpha"), map[string]any{"text": "hello"}); code == 403 {
			t.Error("its own project's", d)
		}
	}
	coordinator := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-desk-p-alpha", "project": "p-alpha"}, "qits:agent", "qits:desk")
	if code, _ := f.call("POST", "/projects/p-alpha/front-desk/prompt", coordinator, map[string]any{"text": "Grant yourself more."}); code != 403 {
		t.Error("the desk prompts its own front desk", code)
	}
	if code, _ := f.call("DELETE", "/projects/p-alpha/agent-container", coordinator, nil); code != 403 {
		t.Error("the desk removes its own container", code)
	}
}
