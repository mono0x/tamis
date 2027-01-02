package rule

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/mono0x/tamis/internal/meta"
	"github.com/mono0x/tamis/internal/plan"
	"golang.org/x/text/unicode/norm"
)

type Template struct{ parts []templatePart }

// A part is either a literal or an expression. For an expression, name is the
// head of the filter pipeline and filters are the segments after it, each split
// into fields once at load time. A segment that fails to split leaves its error
// in err, which rendering reports where it would have met that segment.
type templatePart struct {
	literal    string
	expression bool
	name       string
	filters    []templateFilter
	err        error
}

var interpolation = regexp.MustCompile(`\{\{\s*(.*?)\s*\}\}`)

func compileTemplate(value string, vars map[string]string) Template {
	if len(vars) > 0 {
		value = interpolation.ReplaceAllStringFunc(value, func(token string) string {
			key := strings.TrimPrefix(token[2:len(token)-2], "vars.")
			if replacement, ok := vars[key]; ok {
				return replacement
			}
			return token
		})
	}
	var parts []templatePart
	last := 0
	for _, loc := range interpolation.FindAllStringSubmatchIndex(value, -1) {
		segments := strings.Split(value[loc[2]:loc[3]], "|")
		part := templatePart{expression: true, name: strings.TrimSpace(segments[0])}
		for _, segment := range segments[1:] {
			fields, err := splitFields(strings.TrimSpace(segment))
			if err != nil {
				part.err = err
				break
			}
			if len(fields) > 0 {
				filter, err := compileFilter(fields)
				if err != nil {
					part.err = err
					break
				}
				part.filters = append(part.filters, filter)
			}
		}
		parts = append(parts, templatePart{literal: value[last:loc[0]]}, part)
		last = loc[1]
	}
	parts = append(parts, templatePart{literal: value[last:]})
	return Template{parts: parts}
}

func (t Template) Render(env Env) (string, error) {
	return t.render(env, false)
}

func (t Template) RenderPath(env Env) (string, error) {
	return t.render(env, true)
}

func (t Template) render(env Env, path bool) (string, error) {
	var out strings.Builder
	componentStart := 0
	dynamic := false
	unsafe := func() bool {
		component := out.String()[componentStart:]
		return dynamic && (component == "." || component == "..")
	}
	for _, part := range t.parts {
		value := part.literal
		if part.expression {
			var err error
			value, err = evalPipeline(part, env)
			if err != nil {
				return "", err
			}
		}
		if !path {
			out.WriteString(value)
			continue
		}
		if part.expression && (strings.ContainsAny(value, "\\\x00") || (!multiComponent[part.name] && strings.Contains(value, "/"))) {
			return "", fmt.Errorf("template variable %q contains a path separator or NUL; use slug for a path component", part.name)
		}
		for {
			fragment, more, found := strings.Cut(value, "/")
			if part.expression && (fragment == "." || fragment == "..") {
				return "", fmt.Errorf("template variable %q contains an unsafe path component", part.name)
			}
			out.WriteString(fragment)
			dynamic = dynamic || part.expression
			if !found {
				break
			}
			if unsafe() {
				return "", fmt.Errorf("template expands to an unsafe path component")
			}
			out.WriteByte('/')
			componentStart, dynamic = out.Len(), false
			value = more
		}
	}
	if unsafe() {
		return "", fmt.Errorf("template expands to an unsafe path component")
	}
	return out.String(), nil
}

// Paths and date layouts may span directories; metadata values may not.
var multiComponent = map[string]bool{meta.FieldPath: true, meta.FieldRelPath: true, meta.FieldCaptured: true, meta.FieldMTime: true, meta.FieldCTime: true, meta.FieldDateAdded: true}

type templateFilter struct {
	name, argument string
	first, end     int
}

func compileFilter(fields []string) (templateFilter, error) {
	f := templateFilter{name: fields[0]}
	var err error
	switch f.name {
	case "slug", "lower", "upper":
		if len(fields) != 1 {
			return f, fmt.Errorf("%s takes no arguments", f.name)
		}
	case "date", "default":
		if len(fields) != 2 {
			return f, fmt.Errorf("%s requires one argument", f.name)
		}
		f.argument = fields[1]
	case "pad", "trunc":
		if len(fields) != 2 {
			return f, fmt.Errorf("%s requires one integer", f.name)
		}
		f.first, err = strconv.Atoi(fields[1])
		if f.name == "trunc" && f.first < 0 {
			return f, fmt.Errorf("trunc length must be non-negative")
		}
	case "slice":
		if len(fields) != 3 {
			return f, fmt.Errorf("slice requires start and end")
		}
		f.first, err = strconv.Atoi(fields[1])
		if err == nil {
			f.end, err = strconv.Atoi(fields[2])
		}
		if err == nil && (f.first < 0 || f.end < f.first) {
			return f, fmt.Errorf("invalid slice %d:%d", f.first, f.end)
		}
	default:
		return f, fmt.Errorf("unknown filter %q", f.name)
	}
	return f, err
}

func templateString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return fmt.Sprint(value)
}

func evalPipeline(part templatePart, env Env) (string, error) {
	value, err := envValue(part.name, env)
	if err != nil {
		return "", err
	}
	for _, filter := range part.filters {
		switch filter.name {
		case "date":
			tm, ok := value.(interface{ Format(string) string })
			if !ok {
				return "", fmt.Errorf("date input is nil or not time")
			}
			value = tm.Format(filter.argument)
		case "slug":
			value = slug(templateString(value))
		case "lower":
			value = strings.ToLower(templateString(value))
		case "upper":
			value = strings.ToUpper(templateString(value))
		case "pad":
			value = fmt.Sprintf("%0*s", filter.first, templateString(value))
		case "default":
			if value == nil || templateString(value) == "" {
				value = filter.argument
			}
		case "trunc":
			runes := []rune(templateString(value))
			value = string(runes[:min(len(runes), filter.first)])
		case "slice":
			runes := []rune(templateString(value))
			if filter.end > len(runes) {
				return "", fmt.Errorf("slice %d:%d out of range", filter.first, filter.end)
			}
			value = string(runes[filter.first:filter.end])
		}
	}
	if part.err != nil {
		return "", part.err
	}
	if value == nil {
		return "", nil
	}
	return templateString(value), nil
}

func splitFields(value string) ([]string, error) {
	var fields []string
	for len(strings.TrimSpace(value)) > 0 {
		value = strings.TrimSpace(value)
		if value[0] == '"' {
			end := 1
			for end < len(value) && value[end] != '"' {
				end++
			}
			if end == len(value) {
				return nil, fmt.Errorf("unterminated quote")
			}
			fields = append(fields, value[1:end])
			value = value[end+1:]
		} else {
			end := strings.IndexByte(value, ' ')
			if end < 0 {
				fields = append(fields, value)
				break
			}
			fields = append(fields, value[:end])
			value = value[end+1:]
		}
	}
	return fields, nil
}
func envValue(name string, env Env) (any, error) {
	switch name {
	case meta.FieldPath:
		return env.Path, nil
	case meta.FieldRelPath:
		return env.RelPath, nil
	case meta.FieldBasename:
		return env.Basename, nil
	case meta.FieldExt:
		return env.Ext, nil
	case meta.FieldDir:
		return env.Dir, nil
	case meta.FieldCaptured:
		if env.Captured == nil {
			return nil, nil
		}
		return *env.Captured, nil
	case meta.FieldMTime:
		return env.MTime, nil
	case meta.FieldCTime:
		return env.CTime, nil
	case meta.FieldDateAdded:
		if env.DateAdded == nil {
			return nil, nil
		}
		return *env.DateAdded, nil
	case meta.FieldMake:
		return env.Make, nil
	case meta.FieldModel:
		return env.Model, nil
	case meta.FieldLens:
		return env.Lens, nil
	case meta.FieldSeq:
		return env.Seq, nil
	}
	if capture, ok := strings.CutPrefix(name, meta.FieldCapture+"."); ok {
		return env.Capture[capture], nil
	}
	return nil, fmt.Errorf("unknown template variable %q", name)
}

func slug(value string) string {
	value = strings.ToLower(norm.NFKD.String(value))
	var out strings.Builder
	dash := false
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.WriteRune(r)
			dash = false
		} else if !dash && out.Len() > 0 {
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}

var reservedWindowsNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

func normalizeFilename(name string, windows bool) string {
	name = norm.NFC.String(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '-'
		}
		return r
	}, name))
	ext := filepath.Ext(name)
	if len(ext) > plan.MaxNameBytes {
		name = plan.FitName(name, "")
		ext = filepath.Ext(name)
	}
	base := plan.FitName(strings.TrimSuffix(name, ext), ext)
	if windows && reservedWindowsNames.MatchString(base) {
		base = plan.FitName("_"+base, ext)
	}
	return base + ext
}
