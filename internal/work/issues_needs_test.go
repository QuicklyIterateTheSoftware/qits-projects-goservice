package work_test

import "testing"

func TestIssueRefusedWhileRelatedItemWaits(t *testing.T) {
	f := setup(t)
	desk := f.env.Idp.MintClaims(t, map[string]any{"project": f.alpha}, "qits:desk")
	w := str(f.ticket("alpha", "Waits"), "qualifiedId")
	n := str(f.ticket("alpha", "Needed"), "qualifiedId")
	f.must(200, "PATCH", "/work/"+w, f.admin, map[string]any{"needs": []any{map[string]any{"item": n, "status": "VERIFIED"}}})
	issue := func(extra map[string]any) map[string]any {
		b := map[string]any{"archetype": "ISSUE", "title": "Odd", "description": "d", "project": "alpha"}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	msg := "An issue cannot concern " + w + " while it waits on " + n + " at VERIFIED (now REPORTED): file it once those needs are met, or about the item it waits on."

	f.refused(409, msg, "POST", "/work", desk, issue(map[string]any{"relatedTo": w}))
	f.must(201, "POST", "/work", desk, issue(nil))
	f.must(201, "POST", "/work", desk, issue(map[string]any{"relatedTo": n}))

	existing := str(f.must(201, "POST", "/work", desk, issue(nil)), "qualifiedId")
	f.refused(409, msg, "PATCH", "/work/"+existing, f.admin, map[string]any{"relatedTo": w})

	f.must(200, "PATCH", "/work/"+w, f.admin, map[string]any{"needs": []any{map[string]any{"item": n, "status": "REPORTED"}}})
	f.must(201, "POST", "/work", desk, issue(map[string]any{"relatedTo": w}))
	f.must(200, "PATCH", "/work/"+existing, f.admin, map[string]any{"relatedTo": w})
}
