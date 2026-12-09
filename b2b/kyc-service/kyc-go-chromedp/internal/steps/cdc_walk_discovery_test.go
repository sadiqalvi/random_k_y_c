package steps

import "testing"

// The walk's dialog discovery reads a dialog only when something on it passes
// it, and never one with a password field (2026-11-08: pages 107 and 134).
func TestSubmitsSomething(t *testing.T) {
	for html, want := range map[string]bool{
		`<button onclick="apex.submit({request:'Submit',validate:true})">`:                                    true,
		`<button onclick="apex.submit({request:'Back_1'})">`:                                                  false,
		`<input type="password" id="P107_PWD"><button onclick="apex.submit({request:'Submit'})">`:             false,
		`<button onclick="apex.submit('Proceed_x')">`:                                                         true,
		`<button onclick="apex.submit({request:'Cancel'})"><button onclick="apex.submit({request:'Close'})">`: false,
	} {
		if got := submitsSomething(html); got != want {
			t.Errorf("%s: %v", html, got)
		}
	}
}
