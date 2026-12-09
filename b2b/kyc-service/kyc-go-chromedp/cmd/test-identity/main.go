package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func main() {
	profile := env("TEST_PROFILE", "1")
	var cnic, pass, email, mobile, iban string

	if profile == "2" || profile == "discrepancy" || env("TEST_CNIC", "") == "4210100000029" {
		// ID 2: Submitted application with discrepancies / mistakes
		cnic = env("TEST_CNIC", "4210100000029")
		pass = env("TEST_PASSWORD", "TestPass@CDC34")
		email = env("TEST_EMAIL", "test.applicant@example.com")
		mobile = env("TEST_MOBILE", "03001234567")
		iban = env("TEST_IBAN", "PK36SCBL0000001123456702")
		log.Printf("[test-identity] Using Profile 2 (Submitted with Discrepancies) CNIC=%s", cgp.Digits(cnic))
	} else {
		// ID 1: Mid-submission active draft
		cnic = env("TEST_CNIC", env("CGP_USER", "4210100000011"))
		pass = env("TEST_PASSWORD", env("CGP_PASS", "TestPass@CDC12"))
		email = env("TEST_EMAIL", env("CGP_EMAIL", "applicant@example.com"))
		mobile = env("TEST_MOBILE", env("CGP_MOBILE", "03001234567"))
		iban = env("TEST_IBAN", env("CGP_IBAN", "PK36SCBL0000001123456702"))
		log.Printf("[test-identity] Using Profile 1 (Mid-Submission Draft) CNIC=%s", cgp.Digits(cnic))
	}
	action := env("ACTION", "all") // "state", "discrepancy", "email_otp", "mobile_otp", "lookup_bank", "verify_iban", "all", "all_forms"

	log.Printf("[test-identity] Action=%s", action)

	pool := browser.NewPool(2, browser.Config{
		Headless: env("HEADLESS", "true") == "true",
	})

	endpoints := cgp.DefaultEndpoints()
	if v := env("CGP_BASE_URL", ""); v != "" {
		endpoints.BaseURL = v
	}
	if v := env("CGP_INTERMEDIARY_CODE", ""); v != "" {
		endpoints.Intermediary = v
	}

	prov := &steps.BrowserIdentitySessionProvider{
		Pool:           pool,
		Endpoints:      endpoints,
		SessionTimeout: 180 * time.Second,
	}

	ctx := context.Background()
	log.Printf("[test-identity] Logging in as %s...", cgp.Digits(cnic))
	sess, instance, release, err := prov.OpenLive(ctx, cnic, pass)
	if err != nil {
		log.Fatalf("OpenLive failed: %v", err)
	}
	defer release()
	log.Printf("[test-identity] Login OK! Instance: %s", instance)

	// Check Home Status & Discrepancies (especially for ID 2)
	homeURL := fmt.Sprintf("%s/cdc/cgp/r/centralized-gateway-portal/home?session=%s", endpoints.BaseURL, instance)
	homeHTML, err := sess.Get(ctx, homeURL)
	if err == nil {
		hs := cgp.ParseHomeStatus(homeHTML)
		log.Printf("[test-identity] Home Status: DiscrepancyFlag=%v DiscrepancyRows=%d", hs.DiscrepancyFlag, len(hs.Discrepancies))
		for i, d := range hs.Discrepancies {
			log.Printf("[test-identity]   Discrepancy [%d]: Section=%q Field=%q Note=%q URL=%s", i+1, d.Section, d.FieldName, d.Note, d.ResolveURL)
		}
	}

	if action == "discrepancy" {
		return
	}

	flow := cgp.IdentityFlow{S: sess}
	base := cgp.IdentityContext{CNIC: cnic, Instance: instance}

	// 1. Read State Across Sub-steps
	log.Printf("[test-identity] Reading state across sub-steps...")
	st := flow.ReadStateAcrossSubSteps(ctx, base)
	log.Printf("[test-identity] State: Bio=%v Email=%v Mobile=%v IBAN=%v Complete=%v",
		ptrb(st.Biometric), ptrb(st.Email), ptrb(st.Mobile), ptrb(st.IBAN), st.Complete())
	log.Printf("[test-identity] Values: Email=%q Mobile=%q IBAN=%q", st.EmailValue, st.MobileValue, st.IBANValue)
	log.Printf("[test-identity] Text: EmailText=%q MobileText=%q IBANText=%q", st.EmailText, st.MobileText, st.IBANText)

	if action == "state" {
		return
	}

	// 2. Acknowledge Biometric (BIO_Next) if not complete
	if !st.Complete() {
		log.Printf("[test-identity] Executing BIO_Next (wizard activation)...")
		_, err := flow.AcknowledgeBiometric(ctx, base.WithStep(cgp.StepBiometric))
		if err != nil {
			log.Printf("[test-identity] BIO_Next warning/error: %v", err)
		} else {
			log.Printf("[test-identity] BIO_Next OK!")
		}
	}

	// 3. Email OTP
	if action == "email_otp" || action == "all" {
		log.Printf("[test-identity] Sending Email OTP to %s (step 2)...", email)
		nextCtx, err := flow.SendEmailOTP(ctx, base.WithStep(cgp.StepEmail), email)
		if err != nil {
			log.Printf("[test-identity] ✗ SendEmailOTP FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SendEmailOTP SUCCESS! Landed on step: %s", nextCtx.CurrentStep)
		}
	}

	// 4. Mobile OTP
	if action == "mobile_otp" || action == "all" {
		log.Printf("[test-identity] Sending Mobile OTP to %s (step 3)...", mobile)
		nextCtx, err := flow.SendSMSOTP(ctx, base.WithStep(cgp.StepMobile), mobile, cgp.OwnerSelf, "", "", false)
		if err != nil {
			log.Printf("[test-identity] ✗ SendSMSOTP FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SendSMSOTP SUCCESS! Landed on step: %s", nextCtx.CurrentStep)
		}
	}

	// 5. IBAN Bank Lookup
	if action == "lookup_bank" || action == "all" {
		log.Printf("[test-identity] Looking up bank name for IBAN %s (step 4)...", iban)
		bank, err := flow.LookupBankName(ctx, base.WithStep(cgp.StepIBAN), iban)
		if err != nil {
			log.Printf("[test-identity] ✗ LookupBankName FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ LookupBankName SUCCESS! Resolved Bank: %q", bank)
		}
	}

	// 6. IBAN Verification
	if action == "verify_iban" {
		log.Printf("[test-identity] Verifying IBAN %s (step 4)...", iban)
		bank, _ := flow.LookupBankName(ctx, base.WithStep(cgp.StepIBAN), iban)
		res, err := flow.VerifyIBAN(ctx, base.WithStep(cgp.StepIBAN), iban, bank)
		if err != nil {
			log.Printf("[test-identity] ✗ VerifyIBAN FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ VerifyIBAN SUCCESS! Redirect: %s (bank: %s)", res.Redirect, bank)
		}
	}

	// 7. Personal Information (Page 52) Prefill & AKSA Read
	if action == "personal_prefill" || action == "all" || action == "all_forms" {
		log.Printf("[test-identity] Fetching Personal Prefill & AKSA from Page 52...")
		pflow := cgp.PersonalFlow{S: sess}
		prefill, err := pflow.FetchPersonalPrefill(ctx, cnic, instance)
		if err != nil {
			log.Printf("[test-identity] ✗ FetchPersonalPrefill FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ FetchPersonalPrefill SUCCESS! AKSA FullName=%q FatherName=%q PermAddr=%q Birthplace=%q",
				prefill.Aksa.FullName, prefill.Aksa.FatherHusbandName, prefill.Aksa.PermanentAddress, prefill.Aksa.Birthplace)
			log.Printf("[test-identity] Readonly fields from CDC: %v", prefill.Readonly)
			log.Printf("[test-identity] AccountType from Page 52: %q", prefill.AccountType)
		}
	}

	// 8. Personal Information (Page 52) Live Submit (Sub-step 1 & 2)
	if action == "personal_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting Personal Details on Page 52...")
		pflow := cgp.PersonalFlow{S: sess}
		prefill, _ := pflow.FetchPersonalPrefill(ctx, cnic, instance)
		details := cgp.PersonalDetailsAnswers{
			Salutation:                "MR",
			FullName:                  prefill.Aksa.FullName,
			FatherHusbandRelationship: "FATHER",
			FatherHusbandName:         prefill.Aksa.FatherHusbandName,
			CNICDocType:               "smartid",
			CountryOfBirth:            "PAK",
			DateOfBirth:               "1989-01-01",
			Gender:                    "M",
			MaritalStatus:             "1",
			PlaceOfBirth:              "KARACHI",
			AccountType:               prefill.AccountType,
		}
		res1, err := pflow.SubmitPersonalDetails(ctx, cnic, instance, details)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitPersonalDetails FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitPersonalDetails SUCCESS! Redirect: %s", res1.Redirect)
		}

		log.Printf("[test-identity] Submitting Address Details on Page 52...")
		same := false
		addr := cgp.AddressAnswers{
			PermanentAddress: prefill.Aksa.PermanentAddress,
			PermanentCity:    "KARACHI",
			MailingDiffers:   &same,
			ResidentStatus:   "7",
			PermanentCountry: "PAK",
			MailingCountry:   "PAK",
		}
		res2, err := pflow.SubmitAddress(ctx, cnic, instance, addr)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitAddress FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitAddress SUCCESS! Redirect: %s", res2.Redirect)
		}
	}

	// 9. Profession (Page 54)
	if action == "profession_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting Profession on Page 54...")
		profflow := cgp.ProfessionFlow{S: sess}
		panswers := cgp.ProfessionAnswers{
			SourceOfIncome:         "P001",
			GrossAnnualIncome:      "J01",
			ProfessionIndustry:     "Others (Please specify)",
			IndustryOther:          "Information Technology",
			EmployerOrBusinessName: "Tech Corp",
			JobTitle:               "Software Engineer",
			Department:             "Engineering",
			EmployerAddress:        "Shahrah-e-Faisal",
			EmployerCity:           "KARACHI",
			EmployerCountry:        "PAK",
		}
		res, err := profflow.SubmitProfession(ctx, cnic, instance, panswers)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitProfession FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitProfession SUCCESS! Redirect: %s", res.Redirect)
		}
	}

	// 10. FATCA (Page 55)
	if action == "fatca_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting FATCA on Page 55...")
		fatcaflow := cgp.FatcaFlow{S: sess}
		no := false
		fans := cgp.FatcaAnswers{
			IsUSAPerson:                 &no,
			BornInUSA:                   &no,
			USAMailAddress:              &no,
			USAPOAOrAuthorisedSignatory: &no,
			USATelephone:                &no,
			TaxResidenceCountry:         "PAK",
			TIN:                         cnic,
		}
		res, err := fatcaflow.SubmitFatca(ctx, cnic, instance, fans)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitFatca FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitFatca SUCCESS! Redirect: %s", res.Redirect)
		}
	}

	// 11. Nominee (Page 54, Step 3)
	if action == "nominee_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting Nominee on Page 54...")
		nomflow := cgp.NomineeFlow{S: sess}
		// nil answers => applicant opted out of nominee
		res, err := nomflow.SubmitNominee(ctx, cnic, instance, nil)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitNominee FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitNominee SUCCESS! Redirect: %s", res.Redirect)
		}
	}

	// 12. SDD / AML (Page 55, Step 2)
	if action == "sdd_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting SDD / AML on Page 55...")
		sddflow := cgp.SddFlow{S: sess}
		f := false
		sans := cgp.SddAnswers{
			IsPEP:              &f,
			AccountOpenRefused: &f,
			OffshoreTaxLinks:   &f,
			DealsPreciousItems: &f,
			IsDualNational:     &f,
		}
		res, err := sddflow.Submit(ctx, cnic, instance, "", sans)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitSdd FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitSdd SUCCESS! Redirect: %s", res.Redirect)
		}
	}

	// 13. Zakat Exemption (Page 54, Step 4)
	if action == "zakat_submit" || action == "all_forms" {
		log.Printf("[test-identity] Submitting Zakat on Page 54...")
		zflow := cgp.ZakatFlow{S: sess}
		zans := cgp.ZakatAnswers{
			Status: "5", // Muslim Zakat Deductible
		}
		res, err := zflow.Submit(ctx, cnic, instance, "", zans)
		if err != nil {
			log.Printf("[test-identity] ✗ SubmitZakat FAILED: %v", err)
		} else {
			log.Printf("[test-identity] ✓ SubmitZakat SUCCESS! Redirect: %s", res.Redirect)
		}
	}

	log.Printf("[test-identity] All tests finished.")
}

func ptrb(b *bool) string {
	if b == nil {
		return "unknown"
	}
	if *b {
		return "verified"
	}
	return "not verified"
}
