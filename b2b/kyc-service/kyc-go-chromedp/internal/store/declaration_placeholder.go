package store

// PlaceholderDeclaration stands in for CDC's final declaration (page 86) until
// the agreements service, a separate codebase that keeps CDC's agreement texts
// current, is connected (owner, 2026-10-29). The review page shows it at once, so
// a person never waits for a worker or for CDC (often down at night) to read
// page 86; they tick it and submit. When that service stores CDC's text as the
// page 86 reference (GetConsentReference), the reference replaces this.
// Change the version whenever the text changes.
const PlaceholderDeclarationVersion = "pypsx-placeholder-86-2026-10-29"

const PlaceholderDeclarationText = `I declare that the information and documents I have given in this application are true, correct and complete, and that I have not withheld any information that is relevant to it.

I authorise CDC and my broker to verify this information and these documents, including with NADRA.

I will tell CDC and my broker about any change to this information.

I understand that my account may be closed if any of this information is found to be false or incomplete.

I agree to be bound by the terms and conditions of CDC's Sahulat account and by the CDC regulations, as amended from time to time.`
