package steps

import "testing"

// A partner's own frontend sends the documented snake_case answer keys; the cgp
// answer structs have no json tags, so those keys must still land.
func TestUnmarshalAnswers_SnakeCaseKeys(t *testing.T) {
	var p professionPayload
	_ = unmarshalAnswers([]byte(`{"password":"x","sub_step":"submit","answers":{
		"source_of_income":"P001","gross_annual_income":"J03","employer_or_business_name":"Acme",
		"undertaking_accepted":true}}`), &p)
	if p.Password != "x" || p.SubStep != "submit" || p.Answers == nil ||
		p.Answers.SourceOfIncome != "P001" || p.Answers.GrossAnnualIncome != "J03" ||
		p.Answers.EmployerOrBusinessName != "Acme" || p.Answers.UndertakingAccepted == nil || !*p.Answers.UndertakingAccepted {
		t.Fatalf("profession: %+v %+v", p, p.Answers)
	}

	var f fatcaPayload
	_ = unmarshalAnswers([]byte(`{"answers":{"is_usa_person":true,"usa_poa_or_authorised_signatory":false,"tin":"4210"}}`), &f)
	if f.Answers == nil || f.Answers.IsUSAPerson == nil || !*f.Answers.IsUSAPerson ||
		f.Answers.USAPOAOrAuthorisedSignatory == nil || f.Answers.TIN != "4210" {
		t.Fatalf("fatca: %+v", f.Answers)
	}

	var n nomineePayload
	_ = unmarshalAnswers([]byte(`{"answers":{"cnic_or_passport":"4210112345678","contact_no":"0300"}}`), &n)
	if n.Answers == nil || n.Answers.CNICOrPassport != "4210112345678" || n.Answers.ContactNo != "0300" {
		t.Fatalf("nominee: %+v", n.Answers)
	}

	// CamelCase still works, and wins when both spellings are sent.
	_ = unmarshalAnswers([]byte(`{"answers":{"SourceOfIncome":"P007","source_of_income":"P001"}}`), &p)
	if p.Answers.SourceOfIncome != "P007" {
		t.Fatalf("camel: %+v", p.Answers)
	}

	// Opted-out nominee stays nil.
	var n2 nomineePayload
	_ = unmarshalAnswers([]byte(`{"answers":null}`), &n2)
	if n2.Answers != nil {
		t.Fatalf("null answers: %+v", n2.Answers)
	}
}
