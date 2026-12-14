/*
Validator — GoStack Request Payload Validation Engine Subsystem.

Naming Metaphor: Why Validator?
The GoStack Validation Subsystem was named Validator because it acts as an incorruptible inspector
verifying the integrity, sanity, and format of every incoming data payload. By rejecting malformed,
missing, or hostile inputs before they reach controller logic, Validator shields application models
from corrupted state.

Purpose:
This file provides a lightweight, interface-driven validation layer for incoming HTTP request data,
extended with a declarative rule composition engine for expressive, Laravel-style field validation.

Philosophy:
We believe request validation should be performant and integrated directly with the routing pipeline.
By compiling structural validators into middleware, we filter bad payloads before executing controller
logic. Rules should read like a policy document, not imperative if-chains — making validation intent
obvious at a glance.

Architecture:
Two complementary layers:
  1. ValidateRequest middleware — decodes the JSON body, invokes the Validator interface, and short-
     circuits with a 422 response on failure. Unchanged from the original design.
  2. Rules engine — a reflect-based composer that iterates a RuleSet map, extracts string
     representations of struct field values, and applies each Rule function in order, collecting
     all failures into a single error map.

Choice:
We chose a function-value approach for Rule (func(field, value string) (bool, string)) over string
tags (e.g. `validate:"required|email"`) to preserve compile-time safety, allow closures for
parameterised rules (MinLength, MaxLength), and avoid a secondary tag parser.

Implementation:
- Validator: interface all request structs must implement to expose their error map.
- ValidateRequest: middleware factory that decodes JSON and dispatches to Validate().
- typeCache: thread-safe sync.Map caching reflection types to amortise repeated parsing cost.
- Rule: a validation function signature — receives field name + string value, returns ok + message.
- RuleSet: a map of struct field names to ordered slices of Rule functions.
- Rules(src, set): reflects over src, coerces each field to string, and runs its rules.
- Built-in rules: Required, IsEmail, IsNumeric, MinLength(n), MaxLength(n), Matches(pattern).
*/
package http

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"mime"
	netHTTP "net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charledeon77/gostack-framework/framework/contract"
)

// ─── Core Validator Interface ──────────────────────────────────────────────────

// Validator defines the interface all request payload structs must implement
// to participate in the ValidateRequest middleware pipeline.
type Validator interface {
	// Validate returns a map of field name → human-readable error message.
	// An empty map (or nil) signals that all fields passed validation.
	Validate() map[string]string
}

// ValidateRequest returns a Middleware that decodes the incoming request payload
// (JSON, application/x-www-form-urlencoded, or multipart/form-data) into req's
// struct type, runs its Validate() method, and short-circuits with HTTP 422 on failure.
//
// Parameters:
//   - req: A zero-value instance of the struct representing the expected payload.
//     The struct must implement Validator.
//
// On success, the decoded and validated value is stored in the request context under
// the key "validated_data" for downstream handler retrieval.
func ValidateRequest(req any) Middleware {
	// Capture the concrete type once at middleware construction time.
	t := reflect.TypeOf(req)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}

	return func(ctx *Context, next NextHandler) error {
		// Allocate a fresh zero-value pointer to the request struct type on each call.
		input := reflect.New(t).Interface()

		if status, err := decodeRequestPayload(ctx, input); err != nil {
			_ = ctx.JSON(status, map[string]string{"error": err.Error()})
			return nil
		}

		if v, ok := input.(Validator); ok {
			if errors := v.Validate(); len(errors) > 0 {
				_ = ctx.JSON(netHTTP.StatusUnprocessableEntity, map[string]any{"errors": errors})
				return nil
			}
		}

		ctx.Set("validated_data", input)
		return next(ctx)
	}
}

// decodeRequestPayload decodes JSON, urlencoded form, or multipart form bodies into dst.
func decodeRequestPayload(ctx *Context, dst any) (int, error) {
	ct := strings.TrimSpace(ctx.Request.Header.Get("Content-Type"))
	mediaType := "application/json"
	if ct != "" {
		parsed, _, err := mime.ParseMediaType(ct)
		if err != nil {
			return netHTTP.StatusBadRequest, fmt.Errorf("Invalid Content-Type header")
		}
		mediaType = strings.ToLower(parsed)
	}

	switch mediaType {
	case "application/json":
		if err := json.NewDecoder(ctx.Request.Body).Decode(dst); err != nil {
			return netHTTP.StatusBadRequest, fmt.Errorf("Invalid JSON format")
		}
		return 0, nil
	case "application/x-www-form-urlencoded", "multipart/form-data":
		if _, err := ctx.PostErr(""); err != nil {
			return netHTTP.StatusBadRequest, fmt.Errorf("Invalid form payload: %w", err)
		}
		if err := bindFormValues(ctx.Request.PostForm, dst); err != nil {
			return netHTTP.StatusBadRequest, err
		}
		return 0, nil
	default:
		return netHTTP.StatusUnsupportedMediaType, fmt.Errorf("Unsupported Content-Type: %s", mediaType)
	}
}

// bindFormValues populates exported struct fields in dst from url.Values using `form`,
// then `json`, then the Go field name.
func bindFormValues(values url.Values, dst any) error {
	if len(values) == 0 {
		return nil
	}
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return fmt.Errorf("validation target must be a non-nil pointer")
	}
	rv = rv.Elem()
	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("validation target must be a struct")
	}

	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		fv := rv.Field(i)
		if !fv.CanSet() {
			continue
		}
		key, ok := formFieldKey(sf)
		if !ok {
			continue
		}
		rawSlice, exists := values[key]
		if !exists || len(rawSlice) == 0 {
			continue
		}
		if fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() == reflect.String {
			cp := make([]string, len(rawSlice))
			copy(cp, rawSlice)
			fv.Set(reflect.ValueOf(cp))
			continue
		}
		if err := setScalarField(fv, rawSlice[0]); err != nil {
			return fmt.Errorf("invalid value for field %q: %w", key, err)
		}
	}
	return nil
}

func formFieldKey(sf reflect.StructField) (string, bool) {
	for _, tagKey := range []string{"form", "json"} {
		if raw := sf.Tag.Get(tagKey); raw != "" {
			name := strings.Split(raw, ",")[0]
			if name == "-" {
				return "", false
			}
			if name != "" {
				return name, true
			}
		}
	}
	return sf.Name, true
}

func setScalarField(fv reflect.Value, raw string) error {
	if fv.Kind() == reflect.Ptr {
		elem := reflect.New(fv.Type().Elem())
		if err := setScalarField(elem.Elem(), raw); err != nil {
			return err
		}
		fv.Set(elem)
		return nil
	}

	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetFloat(f)
	}
	return nil
}

// ─── Declarative Rule Engine ───────────────────────────────────────────────────

// Rule is a single validation function. It receives the field name and its string-
// coerced value, and returns whether the value is valid and an error message if not.
//
// Example custom rule:
//
//	noSpaces := func(field, value string) (bool, string) {
//	    if strings.Contains(value, " ") {
//	        return false, field + " must not contain spaces"
//	    }
//	    return true, ""
//	}
type Rule func(field, value string) (ok bool, message string)

// RuleSet maps struct field names (as they appear in the Go struct, e.g. "Email")
// to an ordered slice of Rule functions to apply against that field's value.
//
// Example:
//
//	http.RuleSet{
//	    "Email":    {http.Required, http.IsEmail},
//	    "Password": {http.Required, http.MinLength(8)},
//	}
type RuleSet map[string][]Rule

// Rules reflects over src, extracts the string representation of each field named
// in set, and runs each Rule in the declared order. The first failing rule for each
// field contributes its message to the returned error map. Fields with no failures
// are omitted from the result.
//
// Parameters:
//   - src: A pointer to the struct being validated (typically a request object).
//   - set: The RuleSet declaring which fields to validate and which rules to apply.
//
// Returns a map[string]string of field → error message. An empty map means all rules passed.
//
// Example usage inside a Validator implementation:
//
//	func (r *LoginRequest) Validate() map[string]string {
//	    return http.Rules(r, http.RuleSet{
//	        "Email":    {http.Required, http.IsEmail},
//	        "Password": {http.Required, http.MinLength(8)},
//	    })
//	}
func Rules(src any, set RuleSet) map[string]string {
	errors := make(map[string]string)

	v := reflect.ValueOf(src)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return errors
	}

	for fieldName, rules := range set {
		fieldVal := v.FieldByName(fieldName)
		if !fieldVal.IsValid() || !fieldVal.CanInterface() {
			errors[fieldName] = fieldName + " is an unrecognised field"
			continue
		}

		// Coerce the field value to string for uniform rule processing.
		strVal := fmt.Sprintf("%v", fieldVal.Interface())
		// Treat zero values of numeric types as empty strings for Required checks.
		if fieldVal.IsZero() && fieldVal.Kind() != reflect.String {
			strVal = ""
		}

		for _, rule := range rules {
			if ok, msg := rule(fieldName, strVal); !ok {
				errors[fieldName] = msg
				break // Only the first failing rule is reported per field.
			}
		}
	}

	return errors
}

// ─── Built-in Rules ───────────────────────────────────────────────────────────

// Required rejects empty string values.
//
// Example: http.Required
var Required Rule = func(field, value string) (bool, string) {
	if strings.TrimSpace(value) == "" {
		return false, field + " is required"
	}
	return true, ""
}

// IsEmail rejects values that do not match a standard email address pattern.
//
// Example: http.IsEmail
var IsEmail Rule = func(field, value string) (bool, string) {
	// RFC 5322 simplified pattern — sufficient for server-side sanity checks.
	pattern := `^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`
	matched, _ := regexp.MatchString(pattern, value)
	if !matched {
		return false, field + " must be a valid email address"
	}
	return true, ""
}

// IsNumeric rejects values that contain non-digit characters.
//
// Example: http.IsNumeric
var IsNumeric Rule = func(field, value string) (bool, string) {
	matched, _ := regexp.MatchString(`^\d+$`, value)
	if !matched {
		return false, field + " must be a numeric value"
	}
	return true, ""
}

// MinLength returns a Rule that rejects values shorter than n Unicode characters.
//
// Example: http.MinLength(8)
func MinLength(n int) Rule {
	return func(field, value string) (bool, string) {
		if utf8.RuneCountInString(value) < n {
			return false, fmt.Sprintf("%s must be at least %d characters", field, n)
		}
		return true, ""
	}
}

// MaxLength returns a Rule that rejects values longer than n Unicode characters.
//
// Example: http.MaxLength(255)
func MaxLength(n int) Rule {
	return func(field, value string) (bool, string) {
		if utf8.RuneCountInString(value) > n {
			return false, fmt.Sprintf("%s must not exceed %d characters", field, n)
		}
		return true, ""
	}
}

// Matches returns a Rule that rejects values not matching the given regular expression.
// SEC-28: Uses regexp.Compile instead of MustCompile so a malformed pattern returns
// a validation error message rather than panicking the server process.
//
// Example: http.Matches(`^[a-zA-Z]+$`)
func Matches(pattern string) Rule {
	compiled, compileErr := regexp.Compile(pattern)
	return func(field, value string) (bool, string) {
		if compileErr != nil {
			return false, fmt.Sprintf("%s validation rule has an invalid pattern: %v", field, compileErr)
		}
		if !compiled.MatchString(value) {
			return false, fmt.Sprintf("%s format is invalid", field)
		}
		return true, ""
	}
}

// IsUnique returns a Rule that queries a database to ensure the field value is unique in the specified table and column.
//
// Security: table and column names are validated against a strict alphanumeric+underscore allowlist
// before being interpolated into the SQL query, preventing SQL injection attacks.
// SEC-29: Uses driver-aware placeholder syntax ($1 for PostgreSQL, ? for MySQL/SQLite).
// F-090: Fails closed on any error (never permits duplicate on scan failure), hides raw driver error.
func IsUnique(db contract.Database, table, column string) Rule {
	return func(field, value string) (bool, string) {
		if db == nil {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		// Guard against SQL injection: only allow safe identifier characters.
		if !isSafeIdentifier(table) || !isSafeIdentifier(column) {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}

		placeholder := "?"
		if drv := db.Driver(); drv == "postgres" || drv == "cockroach" || drv == "cockroachdb" {
			placeholder = "$1"
		}
		query := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s", table, column, placeholder)
		result, err := db.Query(query, value)
		if err != nil {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}

		rows, ok := result.(*sql.Rows)
		if !ok {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		defer rows.Close()

		var count int
		if rows.Next() {
			if err := rows.Scan(&count); err != nil {
				return false, fmt.Sprintf("%s uniqueness check unavailable", field)
			}
			if count > 0 {
				return false, fmt.Sprintf("%s has already been taken", field)
			}
		}
		if err := rows.Err(); err != nil {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		return true, ""
	}
}

// isSafeIdentifier checks that a database identifier (table/column name) contains
// only alphanumeric characters and underscores, preventing SQL injection.
var safeIdentifierPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func isSafeIdentifier(name string) bool {
	return safeIdentifierPattern.MatchString(name)
}

// In returns a Rule that accepts only values present in allowed (PAR-18).
func In(allowed ...string) Rule {
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		set[a] = true
	}
	return func(field, value string) (bool, string) {
		if !set[value] {
			return false, fmt.Sprintf("%s must be one of [%s]", field, strings.Join(allowed, ", "))
		}
		return true, ""
	}
}

// Confirmed returns a Rule that requires the field value to equal otherValue (PAR-18).
func Confirmed(otherValue string) Rule {
	return func(field, value string) (bool, string) {
		if value != otherValue {
			return false, field + " confirmation does not match"
		}
		return true, ""
	}
}

// Exists returns a Rule that verifies value exists in table.column (PAR-18).
func Exists(db contract.Database, table, column string) Rule {
	return func(field, value string) (bool, string) {
		if db == nil || !isSafeIdentifier(table) || !isSafeIdentifier(column) {
			return false, fmt.Sprintf("%s existence check unavailable", field)
		}
		placeholder := "?"
		if drv := db.Driver(); drv == "postgres" || drv == "cockroach" || drv == "cockroachdb" {
			placeholder = "$1"
		}
		query := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s", table, column, placeholder)
		result, err := db.Query(query, value)
		if err != nil {
			return false, fmt.Sprintf("%s existence check unavailable", field)
		}
		rows, ok := result.(*sql.Rows)
		if !ok {
			return false, fmt.Sprintf("%s existence check unavailable", field)
		}
		defer rows.Close()

		var count int
		if rows.Next() {
			if err := rows.Scan(&count); err != nil {
				return false, fmt.Sprintf("%s existence check unavailable", field)
			}
		}
		if err := rows.Err(); err != nil {
			return false, fmt.Sprintf("%s existence check unavailable", field)
		}
		if count == 0 {
			return false, fmt.Sprintf("selected %s is invalid", field)
		}
		return true, ""
	}
}

// IsUniqueExcept behaves like IsUnique while excluding the record matching exceptColumn=exceptValue (PAR-18).
func IsUniqueExcept(db contract.Database, table, column, exceptColumn string, exceptValue any) Rule {
	return func(field, value string) (bool, string) {
		if db == nil || !isSafeIdentifier(table) || !isSafeIdentifier(column) || !isSafeIdentifier(exceptColumn) {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		p1, p2 := "?", "?"
		if drv := db.Driver(); drv == "postgres" || drv == "cockroach" || drv == "cockroachdb" {
			p1, p2 = "$1", "$2"
		}
		query := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s AND %s != %s", table, column, p1, exceptColumn, p2)
		result, err := db.Query(query, value, exceptValue)
		if err != nil {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		rows, ok := result.(*sql.Rows)
		if !ok {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		defer rows.Close()

		var count int
		if rows.Next() {
			if err := rows.Scan(&count); err != nil {
				return false, fmt.Sprintf("%s uniqueness check unavailable", field)
			}
			if count > 0 {
				return false, fmt.Sprintf("%s has already been taken", field)
			}
		}
		if err := rows.Err(); err != nil {
			return false, fmt.Sprintf("%s uniqueness check unavailable", field)
		}
		return true, ""
	}
}

// RulesWithConfig extends Rules with nested/array paths ("Address.City", "Items.*.Name"),
// custom error messages, and :attribute name substitution (PAR-18).
func RulesWithConfig(src any, set RuleSet, messages map[string]string, attributes map[string]string) map[string]string {
	errs := make(map[string]string)
	v := reflect.ValueOf(src)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return errs
	}

	for pathExpr, ruleList := range set {
		targets := resolveRuleTargets(v, pathExpr)
		for _, target := range targets {
			displayField := target.key
			if attr, ok := attributes[pathExpr]; ok && attr != "" {
				displayField = attr
			} else if attr, ok := attributes[target.key]; ok && attr != "" {
				displayField = attr
			}
			for _, rule := range ruleList {
				ok, msg := rule(displayField, target.val)
				if !ok {
					if custom, exists := messages[pathExpr]; exists && custom != "" {
						msg = strings.ReplaceAll(custom, ":attribute", displayField)
					} else if custom, exists := messages[target.key]; exists && custom != "" {
						msg = strings.ReplaceAll(custom, ":attribute", displayField)
					}
					errs[target.key] = msg
					break
				}
			}
		}
	}
	return errs
}

type ruleTarget struct {
	key string
	val string
}

func resolveRuleTargets(root reflect.Value, pathExpr string) []ruleTarget {
	parts := strings.Split(pathExpr, ".")
	var walk func(cur reflect.Value, idx int, prefix string) []ruleTarget
	walk = func(cur reflect.Value, idx int, prefix string) []ruleTarget {
		if cur.Kind() == reflect.Ptr {
			if cur.IsNil() {
				return []ruleTarget{{key: pathExpr, val: ""}}
			}
			cur = cur.Elem()
		}
		if idx == len(parts) {
			return []ruleTarget{{key: prefix, val: fmt.Sprintf("%v", cur.Interface())}}
		}
		part := parts[idx]
		if part == "*" && (cur.Kind() == reflect.Slice || cur.Kind() == reflect.Array) {
			var out []ruleTarget
			for i := 0; i < cur.Len(); i++ {
				nextPrefix := fmt.Sprintf("%s.%d", prefix, i)
				out = append(out, walk(cur.Index(i), idx+1, nextPrefix)...)
			}
			return out
		}
		if cur.Kind() != reflect.Struct {
			return nil
		}
		fv := cur.FieldByName(part)
		if !fv.IsValid() {
			return []ruleTarget{{key: pathExpr, val: ""}}
		}
		nextPrefix := part
		if prefix != "" {
			nextPrefix = prefix + "." + part
		}
		return walk(fv, idx+1, nextPrefix)
	}
	return walk(root, 0, "")
}
