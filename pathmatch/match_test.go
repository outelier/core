package pathmatch

import "testing"

func TestMatch(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		path    string
		want    bool
	}{
		{name: "globstar matches root file", pattern: "**/*.go", path: "main.go", want: true},
		{name: "globstar matches nested file", pattern: "**/*.go", path: "cmd/main.go", want: true},
		{name: "globstar may be empty", pattern: "src/**/main.go", path: "src/main.go", want: true},
		{name: "globstar spans segments", pattern: "src/**/main.go", path: "src/internal/cmd/main.go", want: true},
		{name: "web brace alternatives", pattern: "web/**/*.{js,ts,tsx}", path: "web/a.ts", want: true},
		{name: "brace alternative does not overmatch", pattern: "web/**/*.{js,ts,tsx}", path: "web/a.css", want: false},
		{name: "ordinary star does not cross slash", pattern: "*.go", path: "cmd/main.go", want: false},
		{name: "question matches one character", pattern: "file?.go", path: "file1.go", want: true},
		{name: "question does not match slash", pattern: "file?.go", path: "file/.go", want: false},
		{name: "character class", pattern: "file[0-9].go", path: "file7.go", want: true},
		{name: "negated class", pattern: "file[!0-9].go", path: "filex.go", want: true},
		{name: "range does not match", pattern: "file[a-c].go", path: "filez.go", want: false},
		{name: "literal comma", pattern: "file,name", path: "file,name", want: true},
		{name: "escaped wildcard literal", pattern: `file\*.go`, path: "file*.go", want: true},
		{name: "escaped class closing bracket", pattern: `file[\]].go`, path: "file].go", want: true},
		{name: "nested globstar memo", pattern: "**/**/missing", path: "a/b", want: false},
		{name: "nested brace alternatives", pattern: "file{a,{b,c}}.go", path: "filec.go", want: true},
		{name: "failed nested brace alternative", pattern: "file{a,{b,c}}.go", path: "filed.go", want: false},
		{name: "terminal globstar", pattern: "src/**", path: "src/a/b", want: true},
		{name: "empty terminal globstar", pattern: "src/**", path: "src", want: true},
		{name: "UTF-8 wildcard", pattern: "*.txt", path: "é.txt", want: true},
		{name: "literal slash path", pattern: "web/app.js", path: "web/app.js", want: true},
		{name: "root pattern does not match nested path", pattern: "main.go", path: "dir/main.go", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Match(test.pattern, test.path)
			if err != nil {
				t.Fatalf("Match(%q, %q) error = %v", test.pattern, test.path, err)
			}
			if got != test.want {
				t.Fatalf("Match(%q, %q) = %t, want %t", test.pattern, test.path, got, test.want)
			}
		})
	}
}

func TestMatchRejectsSlashContainingBraceAlternatives(t *testing.T) {
	for _, pattern := range []string{
		"{src/test,lib/test}/**/*.go",
		"web/{src/js,dist/js}/*.js",
	} {
		t.Run(pattern, func(t *testing.T) {
			if got, err := Match(pattern, "src/test/main.go"); err == nil {
				t.Fatalf("Match(%q) = %t, nil; want slash-containing brace error", pattern, got)
			}
		})
	}
}

func TestMatchRejectsMalformedPatternsBeforeMatching(t *testing.T) {
	for _, pattern := range []string{
		"",
		"/main.go",
		"main.go/",
		"main//go",
		"{main.go",
		"main.go}",
		"{main.go,}",
		"{main.go,{other.go}",
		"file[0-9.go",
		"file[]a.go",
		"{a,[}",
		"file\\",
	} {
		t.Run(pattern, func(t *testing.T) {
			got, err := Match(pattern, "main.go")
			if err == nil {
				t.Fatalf("Match(%q, %q) error = nil, result = %t", pattern, "main.go", got)
			}
		})
	}
}

func TestMatchRejectsNonSlashRelativePaths(t *testing.T) {
	for _, path := range []string{"", "/main.go", "./main.go", ".", "main.go/", "dir//main.go"} {
		t.Run(path, func(t *testing.T) {
			if got, err := Match("**/*.go", path); err == nil || got {
				t.Fatalf("Match(%q, %q) = %t, %v; want invalid path", "**/*.go", path, got, err)
			}
		})
	}
}
