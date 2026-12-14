/*
Purpose:
This file contains the unit test suite for the GoStack HTTP validation rule engine.
It covers the declarative Rules() composer and all built-in Rule functions.

Philosophy:
The rule engine is the first line of defence against malformed user input. Every
built-in rule must be tested against both valid and invalid inputs — including
edge cases like empty strings, Unicode characters, and boundary lengths — so that
developers can trust the rules they compose will behave exactly as documented.

Architecture:
Each test constructs a minimal anonymous struct, invokes Rules() or the rule
function directly, and asserts the presence or absence of error entries. Tests
are entirely self-contained with no shared mutable state.

Choice:
We test Rule functions directly (not via ValidateRequest middleware) to isolate
the rule logic from the HTTP layer, keeping tests fast and free of net/http
setup overhead.

Implementation:
- TestRules_Required: asserts Required rejects blank/whitespace-only values.
- TestRules_IsEmail: asserts IsEmail accepts valid and rejects malformed addresses.
- TestRules_IsNumeric: asserts IsNumeric accepts digit strings and rejects mixed input.
- TestRules_MinLength: asserts MinLength rejects short values and accepts long enough ones.
- TestRules_MaxLength: asserts MaxLength rejects long values and accepts short enough ones.
- TestRules_Matches: asserts Matches rejects values not matching the supplied pattern.
- TestRules_FirstFailOnly: asserts only the first failing rule per field is reported.
- TestRules_UnrecognisedField: asserts an error is returned for unknown struct fields.
- TestRules_PassAll: asserts an empty error map when all rules pass.
*/
package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	netHTTP "net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/charledeon77/gostack-framework/framework/contract"
	_ "modernc.org/sqlite"
)

// ─── Helpers ──────────────────────────────────────────────────────────────────

func assertError(t *testing.T, errors map[string]string, field string) {
	t.Helper()
	if _, ok := errors[field]; !ok {
		t.Errorf("expected error for field %q, got none", field)
	}
}

func assertNoError(t *testing.T, errors map[string]string, field string) {
	t.Helper()
	if msg, ok := errors[field]; ok {
		t.Errorf("unexpected error for field %q: %s", field, msg)
	}
}

// ─── Required ─────────────────────────────────────────────────────────────────

func TestRules_Required(t *testing.T) {
	type req struct{ Name string }

	cases := []struct {
		value   string
		wantErr bool
	}{
		{"", true},
		{"   ", true},
		{"Alice", false},
	}

	for _, c := range cases {
		r := req{Name: c.value}
		errors := Rules(&r, RuleSet{"Name": {Required}})
		if c.wantErr {
			assertError(t, errors, "Name")
		} else {
			assertNoError(t, errors, "Name")
		}
	}
}

// ─── IsEmail ──────────────────────────────────────────────────────────────────

func TestRules_IsEmail(t *testing.T) {
	type req struct{ Email string }

	valid := []string{"user@example.com", "user+tag@sub.domain.io"}
	invalid := []string{"notanemail", "missing@", "@nodomain", "no-at-sign"}

	for _, v := range valid {
		r := req{Email: v}
		if errs := Rules(&r, RuleSet{"Email": {IsEmail}}); len(errs) > 0 {
			t.Errorf("IsEmail(%q) unexpectedly failed: %v", v, errs)
		}
	}
	for _, v := range invalid {
		r := req{Email: v}
		if errs := Rules(&r, RuleSet{"Email": {IsEmail}}); len(errs) == 0 {
			t.Errorf("IsEmail(%q) should have failed but passed", v)
		}
	}
}

// ─── IsNumeric ────────────────────────────────────────────────────────────────

func TestRules_IsNumeric(t *testing.T) {
	type req struct{ Age string }

	valid := []string{"0", "42", "1000"}
	invalid := []string{"", "abc", "12.5", "1e3", " 5"}

	for _, v := range valid {
		r := req{Age: v}
		if errs := Rules(&r, RuleSet{"Age": {IsNumeric}}); len(errs) > 0 {
			t.Errorf("IsNumeric(%q) unexpectedly failed", v)
		}
	}
	for _, v := range invalid {
		r := req{Age: v}
		if errs := Rules(&r, RuleSet{"Age": {IsNumeric}}); len(errs) == 0 {
			t.Errorf("IsNumeric(%q) should have failed but passed", v)
		}
	}
}

// ─── MinLength ────────────────────────────────────────────────────────────────

func TestRules_MinLength(t *testing.T) {
	type req struct{ Password string }

	min8 := MinLength(8)

	r1 := req{Password: "short"}
	if errs := Rules(&r1, RuleSet{"Password": {min8}}); len(errs) == 0 {
		t.Error("MinLength(8): expected error for value 'short'")
	}

	r2 := req{Password: "longenough"}
	if errs := Rules(&r2, RuleSet{"Password": {min8}}); len(errs) > 0 {
		t.Errorf("MinLength(8): unexpected error for value 'longenough': %v", errs)
	}

	// Unicode: "héllo" is 5 runes — should fail MinLength(6).
	r3 := req{Password: "héllo"}
	if errs := Rules(&r3, RuleSet{"Password": {MinLength(6)}}); len(errs) == 0 {
		t.Error("MinLength(6): expected error for 5-rune unicode string")
	}
}

// ─── MaxLength ────────────────────────────────────────────────────────────────

func TestRules_MaxLength(t *testing.T) {
	type req struct{ Bio string }

	max10 := MaxLength(10)

	r1 := req{Bio: "this is way too long for the limit"}
	if errs := Rules(&r1, RuleSet{"Bio": {max10}}); len(errs) == 0 {
		t.Error("MaxLength(10): expected error for long value")
	}

	r2 := req{Bio: "short"}
	if errs := Rules(&r2, RuleSet{"Bio": {max10}}); len(errs) > 0 {
		t.Errorf("MaxLength(10): unexpected error for short value: %v", errs)
	}
}

// ─── Matches ──────────────────────────────────────────────────────────────────

func TestRules_Matches(t *testing.T) {
	type req struct{ Slug string }

	alphaOnly := Matches(`^[a-z\-]+$`)

	r1 := req{Slug: "hello-world"}
	if errs := Rules(&r1, RuleSet{"Slug": {alphaOnly}}); len(errs) > 0 {
		t.Errorf("Matches: unexpected error for 'hello-world': %v", errs)
	}

	r2 := req{Slug: "INVALID_123"}
	if errs := Rules(&r2, RuleSet{"Slug": {alphaOnly}}); len(errs) == 0 {
		t.Error("Matches: expected error for 'INVALID_123'")
	}
}

// ─── First-fail-only ──────────────────────────────────────────────────────────

func TestRules_FirstFailOnly(t *testing.T) {
	type req struct{ Email string }

	// Both Required and IsEmail would fail on an empty string,
	// but only Required's message should appear.
	r := req{Email: ""}
	errs := Rules(&r, RuleSet{"Email": {Required, IsEmail}})

	msg, ok := errs["Email"]
	if !ok {
		t.Fatal("expected error for Email, got none")
	}
	if msg != "Email is required" {
		t.Errorf("expected Required message, got: %q", msg)
	}
}

// ─── Unrecognised field ───────────────────────────────────────────────────────

func TestRules_UnrecognisedField(t *testing.T) {
	type req struct{ Name string }
	r := req{Name: "Alice"}
	errs := Rules(&r, RuleSet{"NonExistentField": {Required}})
	if _, ok := errs["NonExistentField"]; !ok {
		t.Error("expected error for unrecognised field")
	}
}

// ─── All pass ─────────────────────────────────────────────────────────────────

func TestRules_PassAll(t *testing.T) {
	type req struct {
		Email    string
		Password string
	}

	r := req{Email: "user@example.com", Password: "securepass"}
	errs := Rules(&r, RuleSet{
		"Email":    {Required, IsEmail},
		"Password": {Required, MinLength(8)},
	})

	if len(errs) != 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

type multiFormatSignupReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Age      int    `json:"age"`
}

func (r *multiFormatSignupReq) Validate() map[string]string {
	errs := Rules(r, RuleSet{
		"Email":    {Required, IsEmail},
		"Password": {Required, MinLength(8)},
	})
	if r.Age < 18 {
		errs["Age"] = "Age must be at least 18"
	}
	return errs
}

func TestValidateRequest_ContentTypes(t *testing.T) {
	mw := ValidateRequest(multiFormatSignupReq{})

	makeMultipart := func(fields map[string]string) (string, *bytes.Buffer) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatalf("WriteField(%q): %v", k, err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatalf("multipart close: %v", err)
		}
		return w.FormDataContentType(), &buf
	}

	wantInvalidErrors := map[string]string{
		"Email":    "Email must be a valid email address",
		"Password": "Password must be at least 8 characters",
		"Age":      "Age must be at least 18",
	}

	mpInvalidCT, mpInvalidBody := makeMultipart(map[string]string{
		"email":    "not-an-email",
		"password": "short",
		"age":      "15",
	})
	invalidForm := url.Values{
		"email":    {"not-an-email"},
		"password": {"short"},
		"age":      {"15"},
	}.Encode()

	invalidCases := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "json",
			contentType: "application/json",
			body:        `{"email":"not-an-email","password":"short","age":15}`,
		},
		{
			name:        "urlencoded",
			contentType: "application/x-www-form-urlencoded",
			body:        invalidForm,
		},
		{
			name:        "multipart",
			contentType: mpInvalidCT,
			body:        mpInvalidBody.String(),
		},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(netHTTP.MethodPost, "/signup", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			ctx := &Context{Writer: rec, Request: req}

			nextCalled := false
			err := mw(ctx, func(c *Context) error {
				nextCalled = true
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected middleware error: %v", err)
			}
			if nextCalled {
				t.Fatal("expected next handler not to be called on 422")
			}
			if rec.Code != netHTTP.StatusUnprocessableEntity {
				t.Fatalf("expected 422, got %d (%s)", rec.Code, rec.Body.String())
			}

			var resp struct {
				Errors map[string]string `json:"errors"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal 422 response: %v", err)
			}
			if !reflect.DeepEqual(resp.Errors, wantInvalidErrors) {
				t.Fatalf("errors mismatch:\n got: %#v\nwant: %#v", resp.Errors, wantInvalidErrors)
			}
		})
	}

	mpValidCT, mpValidBody := makeMultipart(map[string]string{
		"email":    "alice@example.com",
		"password": "supersecret",
		"age":      "25",
	})
	validForm := url.Values{
		"email":    {"alice@example.com"},
		"password": {"supersecret"},
		"age":      {"25"},
	}.Encode()

	validCases := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "json",
			contentType: "application/json",
			body:        `{"email":"alice@example.com","password":"supersecret","age":25}`,
		},
		{
			name:        "urlencoded",
			contentType: "application/x-www-form-urlencoded",
			body:        validForm,
		},
		{
			name:        "multipart",
			contentType: mpValidCT,
			body:        mpValidBody.String(),
		},
	}

	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(netHTTP.MethodPost, "/signup", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			ctx := &Context{Writer: rec, Request: req}

			nextCalled := false
			err := mw(ctx, func(c *Context) error {
				nextCalled = true
				got, ok := c.Get("validated_data").(*multiFormatSignupReq)
				if !ok || got == nil {
					t.Fatalf("expected *multiFormatSignupReq in validated_data, got %T", c.Get("validated_data"))
				}
				if got.Email != "alice@example.com" || got.Password != "supersecret" || got.Age != 25 {
					t.Fatalf("unexpected decoded struct: %+v", got)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected middleware error: %v", err)
			}
			if !nextCalled {
				t.Fatal("expected next handler to be called for valid payload")
			}
		})
	}

	// Unsupported Content-Type -> 415
	reqUnsupported := httptest.NewRequest(netHTTP.MethodPost, "/signup", strings.NewReader("<xml/>"))
	reqUnsupported.Header.Set("Content-Type", "application/xml")
	recUnsupported := httptest.NewRecorder()
	if err := mw(&Context{Writer: recUnsupported, Request: reqUnsupported}, func(c *Context) error { return nil }); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if recUnsupported.Code != netHTTP.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for unsupported Content-Type, got %d", recUnsupported.Code)
	}
}

type valTestDB struct{ db *sql.DB }

func (d *valTestDB) Connect() error                                            { return nil }
func (d *valTestDB) Query(q string, args ...any) (any, error)                  { return d.db.Query(q, args...) }
func (d *valTestDB) QueryContext(ctx context.Context, q string, args ...any) (any, error) {
	return d.db.QueryContext(ctx, q, args...)
}
func (d *valTestDB) Exec(q string, args ...any) error                  { _, err := d.db.Exec(q, args...); return err }
func (d *valTestDB) ExecContext(ctx context.Context, q string, args ...any) error {
	_, err := d.db.ExecContext(ctx, q, args...)
	return err
}
func (d *valTestDB) BeginTx() (contract.Tx, error) { return nil, nil }
func (d *valTestDB) Driver() string                { return "sqlite" }
func (d *valTestDB) Close() error                  { return d.db.Close() }

func TestRules_PAR18_ParityRulesAndConfig(t *testing.T) {
	rawDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sqlite open: %v", err)
	}
	defer rawDB.Close()
	_, _ = rawDB.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT); INSERT INTO users (id, email) VALUES (1, 'taken@example.com');`)
	db := &valTestDB{db: rawDB}

	// 1. In and Confirmed
	if ok, _ := In("admin", "member")("Role", "member"); !ok {
		t.Error("In should accept 'member'")
	}
	if ok, _ := In("admin", "member")("Role", "guest"); ok {
		t.Error("In should reject 'guest'")
	}
	if ok, _ := Confirmed("secret")("Password", "secret"); !ok {
		t.Error("Confirmed should accept matching value")
	}
	if ok, _ := Confirmed("secret")("Password", "wrong"); ok {
		t.Error("Confirmed should reject mismatched value")
	}

	// 2. Exists and IsUniqueExcept against real table
	if ok, _ := Exists(db, "users", "email")("Email", "taken@example.com"); !ok {
		t.Error("Exists should pass for existing email")
	}
	if ok, _ := Exists(db, "users", "email")("Email", "missing@example.com"); ok {
		t.Error("Exists should fail for missing email")
	}
	if ok, _ := IsUniqueExcept(db, "users", "email", "id", 1)("Email", "taken@example.com"); !ok {
		t.Error("IsUniqueExcept should allow same email on own record id=1")
	}
	if ok, _ := IsUniqueExcept(db, "users", "email", "id", 2)("Email", "taken@example.com"); ok {
		t.Error("IsUniqueExcept should reject taken email for other record id=2")
	}

	// 3. Nested struct, slice wildcard, custom messages & :attribute substitution
	type item struct{ Name string }
	type addr struct{ City string }
	type payload struct {
		Address addr
		Items   []item
	}
	p := payload{
		Address: addr{City: ""},
		Items:   []item{{Name: "ok"}, {Name: ""}},
	}
	errs := RulesWithConfig(&p, RuleSet{
		"Address.City": {Required},
		"Items.*.Name": {Required},
	}, map[string]string{
		"Address.City": "Please enter a valid :attribute",
	}, map[string]string{
		"Address.City": "delivery city",
	})
	if errs["Address.City"] != "Please enter a valid delivery city" {
		t.Fatalf("unexpected custom message: %q", errs["Address.City"])
	}
	if errs["Items.1.Name"] == "" {
		t.Fatal("expected wildcard slice error on Items.1.Name")
	}
	if _, exists := errs["Items.0.Name"]; exists {
		t.Fatal("did not expect error on valid Items.0.Name")
	}
}
