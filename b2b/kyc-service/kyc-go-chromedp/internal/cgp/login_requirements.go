package cgp

import (
	"context"
	"fmt"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// LoginRequirementsError is a portal change/challenge, never evidence of a bad
// password. Fields contain only empty/missing requirements, not actual values.
type LoginRequirementsError struct {
	Fields           []PageSchemaItem
	StructureChanged bool
}

func (e *LoginRequirementsError) Error() string {
	return "Asaan Connect sign-in requires additional information or an updated form mapping"
}
func loginRequirements(ctx context.Context, e Endpoints) (*LoginRequirementsError, error) {
	var state struct {
		User     bool             `json:"user"`
		Password bool             `json:"password"`
		Fields   []PageSchemaItem `json:"fields"`
	}
	script := fmt.Sprintf(`(()=>{const user=%q,pass=%q;const fields=[];for(const node of document.querySelectorAll('input,select,textarea')){const kind=(node.type||node.tagName).toLowerCase();if(['hidden','submit','button'].includes(kind)||!node.id||node.offsetParent===null)continue;const wrap=node.closest('.t-Form-fieldContainer,.apex-item-wrapper,.t-Form-field')||node.parentElement;const required=node.required||node.getAttribute('aria-required')==='true'||!!(wrap&&(wrap.classList.contains('is-required')||wrap.classList.contains('u-Field--required')||wrap.querySelector('.u-Field--required,.a-Form-requiredIndicator,.t-Form-itemRequired')));const locked=node.disabled||node.readOnly;const hasValue=kind==='checkbox'||kind==='radio'?node.checked:!!String(node.value||'').trim();const label=document.querySelector('label[for="'+CSS.escape(node.id)+'"]');fields.push({id:node.id,kind:kind,label:label?label.textContent.trim().slice(0,300):'Additional sign-in information',visible:true,readonly:!!locked,required:!!required,value:hasValue?'present':''});}return {user:!!document.getElementById(user),password:!!document.getElementById(pass),fields};})()`, e.ItemUser, e.ItemPass)
	if err := chromedp.Run(ctx, chromex.Evaluate(script, &state)); err != nil {
		return nil, err
	}
	changed := !state.User || !state.Password
	needed := []PageSchemaItem{}
	for _, f := range state.Fields {
		if changed || (f.ID != e.ItemUser && f.ID != e.ItemPass && f.Required && f.Value == "") {
			f.Value = ""
			needed = append(needed, f)
		}
	}
	if changed || len(needed) > 0 {
		return &LoginRequirementsError{Fields: needed, StructureChanged: changed}, nil
	}
	return nil, nil
}

func (e *LoginRequirementsError) RequiresUserAction() bool { return true }
