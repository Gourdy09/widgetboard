package widgets

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// The rules in this file mirror schema/manifest.schema.json and tools/validate.mjs in the marketplace
// repository (docs/WIDGET_SPEC.md sections 1, 2 and 15). manifest_test.go runs the shared conformance
// cases against it; if the rules change there, regenerate testdata/conformance.json here.

const (
	MaxFiles         = 25
	MaxFileBytes     = 1 << 20
	MaxTotalBytes    = 3 << 20
	MaxManifestBytes = 64 << 10
)

// APIVersions are the widget API majors this host implements (spec section 10.2).
var APIVersions = []int{1}

var (
	allowedExt         = map[string]bool{".json": true, ".js": true, ".css": true, ".svg": true, ".png": true, ".jpg": true, ".webp": true, ".woff2": true, ".md": true, ".txt": true}
	reservedNamespaces = map[string]bool{"core": true, "wb": true, "widgetboard": true}
	categories         = map[string]bool{"finance": true, "markets": true, "weather": true, "time": true, "productivity": true, "system": true, "media": true, "home": true, "news": true, "utilities": true, "other": true}

	reID       = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,37}[a-z0-9])?\.[a-z][a-z0-9-]{1,31}$`)
	reSemver   = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	reFilePath = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*$`)
	reEntryJS  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*\.js$`)
	reEntryCSS = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*\.css$`)
	reAlias    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	reTag      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
	reLicense  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]*$`)
	reHomepage = regexp.MustCompile(`^https://[^\s]+$`)
	reSetKey   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,31}$`)
	reElemKey  = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)
	reHostname = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	reAllDigit = regexp.MustCompile(`^[0-9.]+$`)
	reNsName   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,37}[a-z0-9])?$`)
)

// Manifest is the part of manifest.json the host acts on. Raw is the original document, which is
// what the browser receives, so nothing the author wrote is lost or reordered.
type Manifest struct {
	ID          string
	Version     string
	Name        string
	Entry       string
	Styles      string
	APIRequired int
	MinHost     string
	Aliases     []string
	Network     []string
	SecretKeys  map[string]bool // keys of settings whose type is "secret"
	Raw         json.RawMessage
}

// ParseManifest validates data as a manifest. expectedID is the id implied by where the package came
// from (the registry entry, or the marketplace folder); pass "" to skip that check. It returns every
// problem it finds; a nil Manifest means the package must be rejected.
func ParseManifest(data []byte, expectedID string) (*Manifest, []string) {
	return parseManifest(data, expectedID, false)
}

// parseManifest is ParseManifest; builtin additionally allows the "core" namespace, which only the
// widgets embedded in the WidgetBoard binary may use.
func parseManifest(data []byte, expectedID string, builtin bool) (*Manifest, []string) {
	if len(data) > MaxManifestBytes {
		return nil, []string{fmt.Sprintf("manifest.json is larger than %d bytes", MaxManifestBytes)}
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, []string{"manifest.json is not valid JSON: " + err.Error()}
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, []string{"manifest.json must be an object"}
	}
	c := &checker{}
	c.manifest(root)
	if len(c.problems) > 0 {
		return nil, c.problems // structure first: the cross-field checks assume the right shape
	}
	m := &Manifest{Raw: append(json.RawMessage(nil), data...), SecretKeys: map[string]bool{}}
	m.ID, m.Version, m.Name, m.Entry = root["id"].(string), root["version"].(string), root["name"].(string), root["entry"].(string)
	m.Styles, _ = root["styles"].(string)
	req := root["requires"].(map[string]any)
	m.APIRequired = int(req["api"].(float64))
	m.MinHost, _ = req["min_widgetboard"].(string)
	m.Aliases = strList(root["aliases"])
	if p, ok := root["permissions"].(map[string]any); ok {
		m.Network = strList(p["network"])
	}
	if s, ok := root["settings"].(map[string]any); ok {
		for k, v := range s {
			if v.(map[string]any)["type"] == "secret" {
				m.SecretKeys[k] = true
			}
		}
	}
	c.cross(root, m, expectedID, builtin)
	if len(c.problems) > 0 {
		return nil, c.problems
	}
	return m, nil
}

func strList(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		out = append(out, x.(string))
	}
	return out
}

type checker struct{ problems []string }

func (c *checker) add(at, format string, a ...any) {
	c.problems = append(c.problems, at+" "+fmt.Sprintf(format, a...))
}

// fields checks that obj has only allowed keys and all required ones.
func (c *checker) fields(at string, obj map[string]any, required []string, allowed ...string) {
	ok := map[string]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	for _, k := range required {
		ok[k] = true
		if _, has := obj[k]; !has {
			c.add(at, "must have required property %q", k)
		}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ok[k] {
			c.add(at, "must NOT have additional properties (%q)", k)
		}
	}
}

func (c *checker) str(at string, v any, min, max int, re *regexp.Regexp) (string, bool) {
	s, ok := v.(string)
	if !ok {
		c.add(at, "must be string")
		return "", false
	}
	n := utf8.RuneCountInString(s)
	if n < min {
		c.add(at, "must NOT have fewer than %d characters", min)
		return s, false
	}
	if max > 0 && n > max {
		c.add(at, "must NOT have more than %d characters", max)
		return s, false
	}
	if re != nil && !re.MatchString(s) {
		c.add(at, "must match pattern %s", re)
		return s, false
	}
	return s, true
}

func (c *checker) integer(at string, v any, min, max float64) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) {
		c.add(at, "must be integer")
		return 0, false
	}
	if f < min || f > max {
		c.add(at, "must be >= %.0f and <= %.0f", min, max)
		return 0, false
	}
	return int(f), true
}

func (c *checker) boolean(at string, v any) {
	if _, ok := v.(bool); !ok {
		c.add(at, "must be boolean")
	}
}

func (c *checker) array(at string, v any, min, max int, unique bool) ([]any, bool) {
	arr, ok := v.([]any)
	if !ok {
		c.add(at, "must be array")
		return nil, false
	}
	if len(arr) < min {
		c.add(at, "must NOT have fewer than %d items", min)
	}
	if max > 0 && len(arr) > max {
		c.add(at, "must NOT have more than %d items", max)
	}
	if unique {
		seen := map[string]bool{}
		for _, x := range arr {
			b, _ := json.Marshal(x)
			if seen[string(b)] {
				c.add(at, "must NOT have duplicate items")
				break
			}
			seen[string(b)] = true
		}
	}
	return arr, true
}

func (c *checker) object(at string, v any) (map[string]any, bool) {
	o, ok := v.(map[string]any)
	if !ok {
		c.add(at, "must be object")
	}
	return o, ok
}

func (c *checker) cells(at string, v any) {
	arr, ok := c.array(at, v, 2, 2, false)
	if !ok {
		return
	}
	for i, x := range arr {
		c.integer(fmt.Sprintf("%s/%d", at, i), x, 1, 24)
	}
}

func (c *checker) manifest(m map[string]any) {
	c.fields("/", m, []string{"schema_version", "id", "name", "version", "description", "author", "license", "category", "requires", "entry", "size"},
		"$schema", "aliases", "homepage", "tags", "styles", "refresh", "settings", "elements", "permissions")
	if v, ok := m["$schema"]; ok {
		if _, isStr := v.(string); !isStr {
			c.add("/$schema", "must be string")
		}
	}
	if v, ok := m["schema_version"]; ok && v != float64(1) {
		c.add("/schema_version", "must be equal to constant")
	}
	if v, ok := m["id"]; ok {
		c.str("/id", v, 0, 72, reID)
	}
	if v, ok := m["aliases"]; ok {
		if arr, ok := c.array("/aliases", v, 0, 3, true); ok {
			for i, x := range arr {
				c.str(fmt.Sprintf("/aliases/%d", i), x, 0, 0, reAlias)
			}
		}
	}
	if v, ok := m["name"]; ok {
		c.str("/name", v, 1, 40, nil)
	}
	if v, ok := m["version"]; ok {
		c.str("/version", v, 0, 32, reSemver)
	}
	if v, ok := m["description"]; ok {
		c.str("/description", v, 1, 200, nil)
	}
	if v, ok := m["author"]; ok {
		c.str("/author", v, 1, 60, nil)
	}
	if v, ok := m["homepage"]; ok {
		if s, ok := c.str("/homepage", v, 0, 200, reHomepage); ok {
			_ = s
		}
	}
	if v, ok := m["license"]; ok {
		c.str("/license", v, 0, 40, reLicense)
	}
	if v, ok := m["category"]; ok {
		if s, isStr := v.(string); !isStr || !categories[s] {
			c.add("/category", "must be equal to one of the allowed values")
		}
	}
	if v, ok := m["tags"]; ok {
		if arr, ok := c.array("/tags", v, 0, 8, true); ok {
			for i, x := range arr {
				c.str(fmt.Sprintf("/tags/%d", i), x, 0, 0, reTag)
			}
		}
	}
	if v, ok := m["requires"]; ok {
		if o, ok := c.object("/requires", v); ok {
			c.fields("/requires", o, []string{"api"}, "min_widgetboard")
			if x, ok := o["api"]; ok {
				c.integer("/requires/api", x, 1, 99)
			}
			if x, ok := o["min_widgetboard"]; ok {
				c.str("/requires/min_widgetboard", x, 0, 32, reSemver)
			}
		}
	}
	if v, ok := m["entry"]; ok {
		c.str("/entry", v, 0, 100, reEntryJS)
	}
	if v, ok := m["styles"]; ok {
		c.str("/styles", v, 0, 100, reEntryCSS)
	}
	if v, ok := m["size"]; ok {
		if o, ok := c.object("/size", v); ok {
			c.fields("/size", o, []string{"default"}, "min", "max")
			for _, k := range []string{"default", "min", "max"} {
				if x, ok := o[k]; ok {
					c.cells("/size/"+k, x)
				}
			}
		}
	}
	if v, ok := m["refresh"]; ok {
		if o, ok := c.object("/refresh", v); ok {
			c.fields("/refresh", o, []string{"default"}, "min")
			for _, k := range []string{"default", "min"} {
				if x, ok := o[k]; ok {
					c.integer("/refresh/"+k, x, 1000, 86400000)
				}
			}
		}
	}
	if v, ok := m["settings"]; ok {
		if o, ok := c.object("/settings", v); ok {
			if len(o) > 20 {
				c.add("/settings", "must NOT have more than 20 properties")
			}
			keys := make([]string, 0, len(o))
			for k := range o {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				at := "/settings/" + k
				if !reSetKey.MatchString(k) {
					c.add(at, "property name must match pattern %s", reSetKey)
					continue
				}
				c.setting(at, o[k])
			}
		}
	}
	if v, ok := m["elements"]; ok {
		if arr, ok := c.array("/elements", v, 1, 12, false); ok {
			for i, x := range arr {
				at := fmt.Sprintf("/elements/%d", i)
				if o, ok := c.object(at, x); ok {
					c.fields(at, o, []string{"key", "label"})
					if y, ok := o["key"]; ok {
						c.str(at+"/key", y, 0, 0, reElemKey)
					}
					if y, ok := o["label"]; ok {
						c.str(at+"/label", y, 1, 30, nil)
					}
				}
			}
		}
	}
	if v, ok := m["permissions"]; ok {
		c.permissions("/permissions", v)
	}
}

func (c *checker) permissions(at string, v any) {
	o, ok := c.object(at, v)
	if !ok {
		return
	}
	c.fields(at, o, nil, "network")
	if x, ok := o["network"]; ok {
		if arr, ok := c.array(at+"/network", x, 0, 10, true); ok {
			for i, h := range arr {
				c.hostname(fmt.Sprintf("%s/network/%d", at, i), h)
			}
		}
	}
}

func (c *checker) hostname(at string, v any) {
	s, ok := v.(string)
	if !ok {
		c.add(at, "must be string")
		return
	}
	if len(s) < 4 || len(s) > 253 || reAllDigit.MatchString(s) || !reHostname.MatchString(s) {
		c.add(at, "must be a lower-case DNS host name (no IP address, port or wildcard)")
	}
}

var settingFields = map[string][]string{
	"string":   {"type", "label", "help", "required", "placeholder", "default", "maxLength"},
	"text":     {"type", "label", "help", "required", "placeholder", "default", "maxLength"},
	"number":   {"type", "label", "help", "required", "default", "min", "max", "step"},
	"boolean":  {"type", "label", "help", "default"},
	"select":   {"type", "label", "help", "required", "options", "default"},
	"combobox": {"type", "label", "help", "required", "options", "allowCustom", "default"},
	"secret":   {"type", "label", "help", "required"},
}

func (c *checker) setting(at string, v any) {
	o, ok := c.object(at, v)
	if !ok {
		return
	}
	t, _ := o["type"].(string)
	allowed, known := settingFields[t]
	if !known {
		c.add(at, "has an unknown type %q", t)
		return
	}
	req := []string{"type", "label"}
	if t == "select" || t == "combobox" {
		req = append(req, "options")
	}
	c.fields(at, o, req, allowed...)
	if x, ok := o["label"]; ok {
		c.str(at+"/label", x, 1, 40, nil)
	}
	if x, ok := o["help"]; ok {
		c.str(at+"/help", x, 0, 120, nil)
	}
	if x, ok := o["required"]; ok {
		c.boolean(at+"/required", x)
	}
	if x, ok := o["placeholder"]; ok {
		c.str(at+"/placeholder", x, 0, 60, nil)
	}
	switch t {
	case "string", "text":
		limit := 200
		if t == "text" {
			limit = 2000
		}
		if x, ok := o["default"]; ok {
			c.str(at+"/default", x, 0, limit, nil)
		}
		if x, ok := o["maxLength"]; ok {
			c.integer(at+"/maxLength", x, 1, float64(limit))
		}
	case "number":
		for _, k := range []string{"default", "min", "max"} {
			if x, ok := o[k]; ok {
				if _, isNum := x.(float64); !isNum {
					c.add(at+"/"+k, "must be number")
				}
			}
		}
		if x, ok := o["step"]; ok {
			if f, isNum := x.(float64); !isNum || f <= 0 {
				c.add(at+"/step", "must be a number > 0")
			}
		}
	case "boolean":
		if x, ok := o["default"]; ok {
			c.boolean(at+"/default", x)
		}
	case "select", "combobox":
		if x, ok := o["default"]; ok {
			c.str(at+"/default", x, 0, 60, nil)
		}
		if x, ok := o["allowCustom"]; ok {
			c.boolean(at+"/allowCustom", x)
		}
		if x, ok := o["options"]; ok {
			if arr, ok := c.array(at+"/options", x, 1, 50, false); ok {
				for i, op := range arr {
					oat := fmt.Sprintf("%s/options/%d", at, i)
					if s, isStr := op.(string); isStr {
						c.str(oat, s, 1, 60, nil)
					} else if oo, ok := op.(map[string]any); ok {
						c.fields(oat, oo, []string{"value", "label"})
						c.str(oat+"/value", oo["value"], 1, 60, nil)
						c.str(oat+"/label", oo["label"], 1, 60, nil)
					} else {
						c.add(oat, "must be a string or an object")
					}
				}
			}
		}
	}
}

func optionValues(v any) []string {
	var out []string
	for _, op := range v.([]any) {
		if s, ok := op.(string); ok {
			out = append(out, s)
		} else {
			out = append(out, op.(map[string]any)["value"].(string))
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// cross applies the rules a schema cannot express (spec section 2).
func (c *checker) cross(root map[string]any, m *Manifest, expectedID string, builtin bool) {
	parts := strings.SplitN(m.ID, ".", 2)
	ns, name := parts[0], parts[1]
	if reservedNamespaces[ns] && !(builtin && ns == "core") {
		c.add("id", "namespace %q is reserved", ns)
	}
	if expectedID != "" {
		if ns == "example" {
			c.add("id", "namespace %q is only for the reference widgets in examples/", ns)
		}
		if m.ID != expectedID {
			c.add("id", "%q must match its folder (%s)", m.ID, expectedID)
		}
	}
	for _, a := range m.Aliases {
		// Built-ins may repeat their own name: that is how core.ticker answers to the legacy card type "ticker".
		if a == name && !builtin {
			c.add("aliases", "alias %q repeats the widget name", a)
		}
	}

	size := root["size"].(map[string]any)
	pair := func(k string, fallback [2]int) [2]int {
		v, ok := size[k].([]any)
		if !ok {
			return fallback
		}
		return [2]int{int(v[0].(float64)), int(v[1].(float64))}
	}
	def, min, max := pair("default", [2]int{}), pair("min", [2]int{1, 1}), pair("max", [2]int{24, 24})
	for axis, label := range []string{"columns", "rows"} {
		if min[axis] > def[axis] {
			c.add("size", "min %s (%d) is larger than default (%d)", label, min[axis], def[axis])
		}
		if def[axis] > max[axis] {
			c.add("size", "default %s (%d) is larger than max (%d)", label, def[axis], max[axis])
		}
	}

	if r, ok := root["refresh"].(map[string]any); ok {
		if mn, has := r["min"].(float64); has && r["default"].(float64) < mn {
			c.add("refresh", "default is below refresh.min")
		}
	}

	settings, _ := root["settings"].(map[string]any)
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := settings[k].(map[string]any)
		at := "settings." + k
		switch s["type"] {
		case "select", "combobox":
			vals := optionValues(s["options"])
			seen := map[string]bool{}
			for _, v := range vals {
				if seen[v] {
					c.add(at, "options has duplicate values")
					break
				}
				seen[v] = true
			}
			if d, ok := s["default"].(string); ok && !contains(vals, d) {
				if !(s["type"] == "combobox" && s["allowCustom"] != false) {
					c.add(at, "default %q is not one of the options", d)
				}
			}
		case "number":
			mn, hasMin := s["min"].(float64)
			mx, hasMax := s["max"].(float64)
			if hasMin && hasMax && mn > mx {
				c.add(at, "min is larger than max")
			}
			if d, ok := s["default"].(float64); ok && ((hasMin && d < mn) || (hasMax && d > mx)) {
				c.add(at, "default is outside min..max")
			}
		case "string", "text":
			if d, ok := s["default"].(string); ok {
				if ml, ok := s["maxLength"].(float64); ok && float64(utf8.RuneCountInString(d)) > ml {
					c.add(at, "default is longer than maxLength")
				}
			}
		}
	}

	if els, ok := root["elements"].([]any); ok {
		seen := map[string]bool{}
		for _, e := range els {
			k := e.(map[string]any)["key"].(string)
			if seen[k] {
				c.add("elements", "has duplicate keys")
				break
			}
			seen[k] = true
		}
	}
}
