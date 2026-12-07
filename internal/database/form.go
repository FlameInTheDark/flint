package database

// FieldKind selects the dialog widget for a connection field.
type FieldKind string

const (
	FieldText     FieldKind = "text"
	FieldPassword FieldKind = "password" // masked; stored in the vault, never in the profile file
	FieldNumber   FieldKind = "number"
	FieldSelect   FieldKind = "select"
	FieldBool     FieldKind = "bool"
	FieldPath     FieldKind = "path" // text + native file browse button
)

// FieldOption is one select choice.
type FieldOption struct {
	Value string
	Label string
}

// FieldSpec declares one connection-dialog field for an engine.
// Target routes the value on save:
//   - "host" | "port" | "database" | "user" | "ssl" | "dsn" → Profile fields
//   - "password" → vault (Profile.PasswordRef)
//   - "param:<name>" → Profile.Params[name] (or the vault when Kind is password)
type FieldSpec struct {
	Key         string // stable within the engine's form (input identity)
	Label       string
	Kind        FieldKind
	Placeholder string
	Help        string
	Target      string
	Section     string // "" = main, "advanced" = under the ADVANCED separator
	Options     []FieldOption
	Default     string
	Required    bool
}

// FormFields returns the engine's declared form, or the generic
// host/port/database/user/password/SSL form when none is declared.
func (d *EngineDef) FormFields() []FieldSpec {
	if d == nil {
		return DefaultFormFields(0)
	}
	if len(d.Form) > 0 {
		return d.Form
	}
	return DefaultFormFields(d.DefaultPort)
}

// DefaultFormFields is the fallback spec for engines without a declaration.
func DefaultFormFields(port int) []FieldSpec {
	def := ""
	if port != 0 {
		def = itoa(port)
	}
	return []FieldSpec{
		{Key: "host", Label: "Host", Kind: FieldText, Target: "host", Placeholder: "localhost", Required: true},
		{Key: "port", Label: "Port", Kind: FieldNumber, Target: "port", Placeholder: "5432", Default: def},
		{Key: "database", Label: "Database", Kind: FieldText, Target: "database", Placeholder: "postgres"},
		{Key: "user", Label: "User", Kind: FieldText, Target: "user", Placeholder: "postgres", Required: true},
		{Key: "password", Label: "Password", Kind: FieldPassword, Target: "password", Placeholder: "Password (stored in vault)"},
		{Key: "ssl", Label: "SSL mode", Kind: FieldSelect, Target: "ssl", Options: []FieldOption{
			{Value: "", Label: "(driver default)"},
			{Value: "disable", Label: "disable"},
			{Value: "require", Label: "require"},
			{Value: "verify-ca", Label: "verify-ca"},
			{Value: "verify-full", Label: "verify-full"},
		}},
	}
}

func itoa(n int) string {
	if n == 0 {
		return ""
	}
	return formatInt(n)
}

func formatInt(n int) string {
	// small local itoa (avoid importing strconv for one call site's
	// symmetry with the rest of the package)
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits [12]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}
