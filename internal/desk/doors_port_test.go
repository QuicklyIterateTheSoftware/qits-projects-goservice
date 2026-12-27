package desk_test

import "testing"

// Java DeskAdminRightsDoor.theDesksDoorsBindADeskAdminWithoutTheDeskRoleAndAnAgentsRead: every desk
// door refuses a desk-admin of another project with the binding's 403, and
// never refuses it on its own project. Java
// DeskCoordinatorRightsDoor.theDeskNeverChangesItsOwnRights: the delivery
// desk (qits:desk without qits:desk-admin) may not prompt itself.
func TestTheDeskDoorsOfADeskAdminAndOfTheDesk(t *testing.T) {
	f := setup(t)
	f.sql("insert into project (id, name, slug) values ('p-beta', 'beta', 'beta')")
	deskAdmin := func(project string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-da-" + project, "project": project}, "qits:agent", "qits:desk-admin")
	}
	doors := []struct{ method, path string }{
		{"POST", "/front-desk/prompt"}, {"GET", "/front-desk/last-answer"}, {"GET", "/agents"},
		{"POST", "/front-desk/conversation"}, {"GET", "/front-desk/conversation"}, {"DELETE", "/front-desk/conversation"},
		{"POST", "/agents/ui-builder/start"}, {"POST", "/agents/ui-builder/prompt"}, {"GET", "/agents/ui-builder/last-answer"},
	}
	for _, d := range doors {
		if code, _ := f.call(d.method, "/projects/p-qits"+d.path, deskAdmin("p-beta"), map[string]any{"text": "hello"}); code != 403 {
			t.Error("another project's", d, code)
		}
		if code, _ := f.call(d.method, "/projects/p-qits"+d.path, deskAdmin("p-qits"), map[string]any{"text": "hello"}); code == 403 {
			t.Error("its own project's", d)
		}
	}
	coordinator := f.env.Idp.MintClaims(t, map[string]any{"sub": "tok-desk-p-qits", "project": "p-qits"}, "qits:agent", "qits:desk")
	if code, _ := f.call("POST", "/projects/p-qits/front-desk/prompt", coordinator, map[string]any{"text": "Grant yourself more."}); code != 403 {
		t.Error("the desk prompts its own front desk", code)
	}
	for _, method := range []string{"POST", "DELETE"} { // its own conversation it only reads (qits-5513)
		if code, _ := f.call(method, "/projects/p-qits/front-desk/conversation", coordinator, nil); code != 403 {
			t.Error("the desk replaces its own conversation", method, code)
		}
	}
	f.must(200, "GET", "/projects/p-qits/front-desk/conversation", coordinator, nil)
}
