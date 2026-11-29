package widgets

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// ValidatePackage applies the package rules of spec section 1 and 11.2 step 4 to the downloaded
// files (relative path -> content): file count, names, types, sizes, the manifest, and that entry and
// styles exist. expectedID is the id the registry promised.
func ValidatePackage(files map[string][]byte, expectedID string) (*Manifest, []string) {
	var problems []string
	raw, ok := files["manifest.json"]
	if !ok {
		return nil, []string{"manifest.json is missing"}
	}
	if len(files) > MaxFiles {
		problems = append(problems, fmt.Sprintf("package has %d files (max %d)", len(files), MaxFiles))
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	total := 0
	for _, n := range names {
		data := files[n]
		if !reFilePath.MatchString(n) || len(n) > 100 {
			problems = append(problems, n+": file names must be lower-case letters, digits, . _ - (no leading dot, no spaces)")
		}
		if ext := path.Ext(n); !allowedExt[ext] {
			problems = append(problems, fmt.Sprintf("%s: file type %q is not allowed", n, ext))
		}
		if len(data) > MaxFileBytes {
			problems = append(problems, fmt.Sprintf("%s is %d bytes (max %d)", n, len(data), MaxFileBytes))
		}
		if len(data) == 0 {
			problems = append(problems, n+" is empty")
		}
		if seen[strings.ToLower(n)] {
			problems = append(problems, n+" collides with another file on case-insensitive file systems")
		}
		seen[strings.ToLower(n)] = true
		total += len(data)
	}
	if total > MaxTotalBytes {
		problems = append(problems, fmt.Sprintf("package is %d bytes (max %d)", total, MaxTotalBytes))
	}
	m, mp := ParseManifest(raw, expectedID)
	problems = append(problems, mp...)
	if m != nil {
		for field, p := range map[string]string{"entry": m.Entry, "styles": m.Styles} {
			if p != "" {
				if _, has := files[p]; !has {
					problems = append(problems, fmt.Sprintf("%s %q is not in the package", field, p))
				}
			}
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return m, nil
}
