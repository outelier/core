package covergate

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func readFixture(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func replaceOnce(t *testing.T, text, old, replacement string) string {
	t.Helper()
	if !strings.Contains(text, old) {
		t.Fatalf("fixture does not contain %q", old)
	}
	return strings.Replace(text, old, replacement, 1)
}

func decodeTestYAML(t *testing.T, data []byte) map[string]any {
	t.Helper()
	doc, err := decodeWorkflowYAML(data)
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return doc
}

func testMap(t *testing.T, value any, field string) map[string]any {
	t.Helper()
	mapping, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s has type %T, want mapping", field, value)
	}
	return mapping
}

func testList(t *testing.T, value any, field string) []any {
	t.Helper()
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("%s has type %T, want sequence", field, value)
	}
	return list
}

func testString(t *testing.T, value any, field string) string {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("%s has type %T, want string", field, value)
	}
	return text
}

func workflowJobs(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	return testMap(t, doc["jobs"], "jobs")
}

func workflowSteps(t *testing.T, job map[string]any, field string) []any {
	t.Helper()
	return testList(t, job["steps"], field)
}

func TestReusableWorkflowCallerContract(t *testing.T) {
	fixturePath := os.Getenv("CALLER_FIXTURE")
	expectedCoreRef := "v0.1.0"
	if fixturePath == "" {
		fixturePath = filepath.Join("testdata", "caller.yml")
	} else {
		expectedCoreRef = "v0.1.1"
	}
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read caller fixture: %v", err)
	}
	runCallerContract(t, fixture, expectedCoreRef)
}

func TestReusableWorkflowCallerContractV011(t *testing.T) {
	fixture := readFixture(t, filepath.Join("internal", "covergate", "testdata", "caller.yml"))
	v011 := replaceOnce(t, fixture, "core-ref: v0.1.0", "core-ref: v0.1.1")
	runCallerContract(t, []byte(v011), "v0.1.1")
}

func runCallerContract(t *testing.T, fixture []byte, expectedCoreRef string) {
	t.Helper()
	if err := ValidateCaller(fixture); err != nil {
		t.Fatalf("ValidateCaller rejected the committed fixture: %v", err)
	}

	doc := decodeTestYAML(t, fixture)
	if name := testString(t, doc["name"], "name"); name != "Consumer CI" {
		t.Fatalf("caller name = %q", name)
	}
	jobs := workflowJobs(t, doc)
	if len(jobs) != 1 {
		t.Fatalf("caller jobs = %v, want exactly one quality job", sortedKeys(jobs))
	}
	quality := testMap(t, jobs["quality"], "quality")
	if got := testString(t, quality["uses"], "quality.uses"); got != ReusableWorkflowUse {
		t.Fatalf("quality.uses = %q, want %q", got, ReusableWorkflowUse)
	}
	if _, ok := quality["steps"]; ok {
		t.Fatal("caller must not declare steps")
	}
	if _, ok := quality["runs-on"]; ok {
		t.Fatal("caller must not declare runs-on")
	}
	inputs := testMap(t, quality["with"], "quality.with")
	if len(inputs) != 2 {
		t.Fatalf("caller inputs = %v, want exactly go-version and core-ref", inputs)
	}
	if got := testString(t, inputs["go-version"], "go-version"); got != RequiredGoVersion {
		t.Fatalf("caller go-version = %q, want %q", got, RequiredGoVersion)
	}
	coreRef := testString(t, inputs["core-ref"], "core-ref")
	if coreRef != expectedCoreRef {
		t.Fatalf("caller core-ref = %q, want %q", coreRef, expectedCoreRef)
	}
	coreRefInput := "core-ref: " + coreRef
	minorCoreRef := coreRef[:strings.LastIndex(coreRef, ".")]
	if got := testString(t, doc["permissions"].(map[string]any)["contents"], "permissions.contents"); got != "read" {
		t.Fatalf("caller permissions contents = %q", got)
	}

	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	if err := ValidateReusableWorkflow([]byte(reusable)); err != nil {
		t.Fatalf("ValidateReusableWorkflow rejected the committed workflow: %v", err)
	}
	reusableDoc := decodeTestYAML(t, []byte(reusable))
	if name := testString(t, reusableDoc["name"], "name"); name != ReusableWorkflowName {
		t.Fatalf("reusable workflow name = %q, want %q", name, ReusableWorkflowName)
	}
	on := testMap(t, reusableDoc["on"], "on")
	if len(on) != 1 {
		t.Fatalf("reusable workflow has extra triggers: %v", on)
	}
	callSpec := testMap(t, on["workflow_call"], "workflow_call")
	if _, ok := callSpec["secrets"]; ok {
		t.Fatal("reusable workflow declares secrets")
	}
	declared := testMap(t, callSpec["inputs"], "workflow_call.inputs")
	names := make([]string, 0, len(declared))
	for name := range declared {
		names = append(names, name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "core-ref,go-version" {
		t.Fatalf("workflow_call inputs = %v, want exactly core-ref and go-version", names)
	}
	for _, name := range names {
		spec := testMap(t, declared[name], "input "+name)
		if required, ok := spec["required"].(bool); !ok || !required {
			t.Fatalf("input %s is not required", name)
		}
		if kind := testString(t, spec["type"], "input "+name+" type"); kind != "string" {
			t.Fatalf("input %s type = %q, want string", name, kind)
		}
	}

	invalid := []struct {
		name        string
		old         string
		replacement string
		want        string
	}{
		{"sha workflow ref", "@v0", "@0123456789abcdef0123456789abcdef01234567", "workflow major"},
		{"branch workflow ref", "@v0", "@main", "workflow major"},
		{"minor workflow ref", "@v0", "@v1", "workflow major"},
		{"major core-ref alias", coreRefInput, "core-ref: v0", "core-ref"},
		{"minor core-ref", coreRefInput, "core-ref: " + minorCoreRef, "core-ref"},
		{"sha core-ref", coreRefInput, "core-ref: 0123456789abcdef0123456789abcdef01234567", "core-ref"},
		{"branch core-ref", coreRefInput, "core-ref: main", "core-ref"},
		{"latest core-ref", coreRefInput, "core-ref: latest", "core-ref"},
		{"metadata core-ref", coreRefInput, "core-ref: " + coreRef + "+build", "core-ref"},
		{"leading-zero prerelease", coreRefInput, "core-ref: " + coreRef + "-01", "core-ref"},
		{"empty prerelease member", coreRefInput, "core-ref: " + coreRef + "-alpha..1", "core-ref"},
		{"empty leading prerelease member", coreRefInput, "core-ref: " + coreRef + "-.alpha", "core-ref"},
		{"empty trailing prerelease member", coreRefInput, "core-ref: " + coreRef + "-alpha.", "core-ref"},
		{"extra input", "      " + coreRefInput, "      " + coreRefInput + "\n      extra: value", "inputs"},
		{"missing input", "      " + coreRefInput + "\n", "", "core-ref"},
		{"numeric go-version", "go-version: \"1.27.5\"", "go-version: 1.27", "go-version"},
		{"write permission", "contents: read", "contents: write", "contents"},
		{"extra permission", "contents: read", "contents: read\n  id-token: write", "permission"},
		{"top-level secrets block", "permissions:\n  contents: read", "permissions:\n  contents: read\nsecrets:\n  token: value", "secrets"},
		{"job secrets", "    with:", "    secrets: inherit\n    with:", "secrets"},
		{"job write permission", "    with:", "    permissions:\n      contents: write\n    with:", "contents"},
		{"job runs-on", "    with:", "    runs-on: ubuntu-24.04\n    with:", "runs-on"},
		{"step-level call", "    with:", "    steps:\n      - uses: " + ReusableWorkflowUse + "\n    with:", "step-level"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			broken := replaceOnce(t, string(fixture), tc.old, tc.replacement)
			err := ValidateCaller([]byte(broken))
			if err == nil {
				t.Fatalf("ValidateCaller accepted %s", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("ValidateCaller error = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("swapped caller values", func(t *testing.T) {
		broken := replaceOnce(t, string(fixture), "go-version: \"1.27.5\"", "go-version: \""+coreRef+"\"")
		broken = replaceOnce(t, broken, coreRefInput, "core-ref: v1.27.5")
		if err := ValidateCaller([]byte(broken)); err == nil {
			t.Fatal("ValidateCaller accepted swapped go-version and core-ref")
		}
	})

	t.Run("canonical prerelease core-ref", func(t *testing.T) {
		valid := replaceOnce(t, string(fixture), coreRefInput, "core-ref: "+coreRef+"-rc.1")
		if err := ValidateCaller([]byte(valid)); err != nil {
			t.Fatalf("ValidateCaller rejected a canonical prerelease tag: %v", err)
		}
	})

	t.Run("alternate job id", func(t *testing.T) {
		valid := replaceOnce(t, string(fixture), "  quality:", "  ci:")
		if err := ValidateCaller([]byte(valid)); err != nil {
			t.Fatalf("ValidateCaller rejected an alternate call job id: %v", err)
		}
	})

	t.Run("unrelated safe job", func(t *testing.T) {
		safe := string(fixture) + "  lint:\n    runs-on: ubuntu-24.04\n    permissions:\n      contents: read\n    steps:\n      - uses: actions/checkout@v7\n"
		if err := ValidateCaller([]byte(safe)); err != nil {
			t.Fatalf("ValidateCaller rejected an unrelated read-only job: %v", err)
		}
	})

	t.Run("unrelated write job", func(t *testing.T) {
		broken := string(fixture) + "  lint:\n    runs-on: ubuntu-24.04\n    permissions:\n      contents: write\n    steps:\n      - uses: actions/checkout@v7\n"
		err := ValidateCaller([]byte(broken))
		if err == nil {
			t.Fatal("ValidateCaller accepted an unrelated write job")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "contents") {
			t.Fatalf("ValidateCaller error = %v, want contents permission rejection", err)
		}
	})

	t.Run("unrelated secret job", func(t *testing.T) {
		broken := string(fixture) + "  lint:\n    runs-on: ubuntu-24.04\n    secrets: inherit\n"
		err := ValidateCaller([]byte(broken))
		if err == nil {
			t.Fatal("ValidateCaller accepted an unrelated secret job")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "secrets") {
			t.Fatalf("ValidateCaller error = %v, want secrets rejection", err)
		}
	})

	t.Run("duplicate call", func(t *testing.T) {
		broken := string(fixture) + "  other:\n    uses: " + ReusableWorkflowUse + "\n    with:\n      go-version: \"1.27.5\"\n      core-ref: " + coreRef + "\n"
		err := ValidateCaller([]byte(broken))
		if err == nil {
			t.Fatal("ValidateCaller accepted duplicate reusable workflow calls")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "exactly one") {
			t.Fatalf("ValidateCaller error = %v, want exactly-one-call rejection", err)
		}
	})

	t.Run("disguised step-level call", func(t *testing.T) {
		broken := string(fixture) + "  sneak:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: " + ReusableWorkflowUse + "\n        with:\n          go-version: \"1.27.5\"\n          core-ref: " + coreRef + "\n"
		err := ValidateCaller([]byte(broken))
		if err == nil {
			t.Fatal("ValidateCaller accepted a disguised step-level workflow call")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "step-level") {
			t.Fatalf("ValidateCaller error = %v, want step-level rejection", err)
		}
	})

	t.Run("no job-level call", func(t *testing.T) {
		broken := replaceOnce(t, string(fixture), "    uses: "+ReusableWorkflowUse+"\n", "")
		if err := ValidateCaller([]byte(broken)); err == nil {
			t.Fatal("ValidateCaller accepted a caller without a job-level reusable workflow call")
		}
	})

	t.Run("extra job", func(t *testing.T) {
		broken := string(fixture) + "  extra:\n    runs-on: ubuntu-24.04\n    permissions:\n      contents: write\n    steps:\n      - uses: actions/checkout@main\n"
		if err := ValidateCaller([]byte(broken)); err == nil {
			t.Fatal("ValidateCaller accepted an extra job")
		}
	})

	t.Run("extra call job", func(t *testing.T) {
		broken := string(fixture) + "  other:\n    uses: " + ReusableWorkflowUse + "\n    with:\n      go-version: \"1.27.5\"\n      core-ref: " + coreRef + "\n"
		if err := ValidateCaller([]byte(broken)); err == nil {
			t.Fatal("ValidateCaller accepted an extra reusable workflow call")
		}
	})
}

func expectedWorkflowMatrix() map[string]Platform {
	return map[string]Platform{
		"ubuntu-24.04":     {GOOS: "linux", GOARCH: "amd64"},
		"ubuntu-24.04-arm": {GOOS: "linux", GOARCH: "arm64"},
		"macos-15-intel":   {GOOS: "darwin", GOARCH: "amd64"},
		"macos-15":         {GOOS: "darwin", GOARCH: "arm64"},
		"windows-2025":     {GOOS: "windows", GOARCH: "amd64"},
		"windows-11-arm":   {GOOS: "windows", GOARCH: "arm64"},
	}
}

func workflowMatrix(t *testing.T, doc map[string]any) map[string]Platform {
	t.Helper()
	jobs := workflowJobs(t, doc)
	job := testMap(t, jobs[CoverageJobID], CoverageJobID)
	strategy := testMap(t, job["strategy"], "strategy")
	matrix := testMap(t, strategy["matrix"], "matrix")
	include := testList(t, matrix["include"], "matrix.include")
	got := make(map[string]Platform, len(include))
	for _, raw := range include {
		entry := testMap(t, raw, "matrix include")
		runner := testString(t, entry["runner"], "runner")
		goos := testString(t, entry["goos"], "goos")
		goarch := testString(t, entry["goarch"], "goarch")
		if _, exists := got[runner]; exists {
			t.Fatalf("duplicate matrix runner %q", runner)
		}
		got[runner] = Platform{GOOS: goos, GOARCH: goarch}
	}
	return got
}

func TestWorkflowPinsAndPermissions(t *testing.T) {
	workflows := map[string]string{
		"self":     readFixture(t, filepath.Join(".github", "workflows", "ci.yml")),
		"reusable": readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml")),
	}
	expected := map[string]string{
		"actions/checkout":          "v7",
		"actions/setup-go":          "v7",
		"actions/upload-artifact":   "v7",
		"actions/download-artifact": "v8",
		"extractions/setup-just":    "v4",
	}
	seen := make(map[string]bool)
	for name, text := range workflows {
		doc := decodeTestYAML(t, []byte(text))
		if err := ValidateSelfWorkflow([]byte(text)); err != nil && name == "self" {
			t.Fatalf("ValidateSelfWorkflow rejected ci.yml: %v", err)
		}
		if err := ValidateReusableWorkflow([]byte(text)); err != nil && name == "reusable" {
			t.Fatalf("ValidateReusableWorkflow rejected reusable-go-ci.yml: %v", err)
		}
		for _, use := range collectUses(doc) {
			repo, ref, ok := strings.Cut(use, "@")
			if !ok || ref == "" || ref == "main" || ref == "master" {
				t.Fatalf("%s has an unsafe action ref %q", name, use)
			}
			if want, known := expected[repo]; known {
				seen[repo] = true
				if ref != want {
					t.Fatalf("%s uses %s@%s, want @%s", name, repo, ref, want)
				}
			}
		}
		permissions := testMap(t, doc["permissions"], "permissions")
		if len(permissions) != 1 {
			t.Fatalf("%s top-level permissions = %v, want contents: read only", name, permissions)
		}
		if got := testString(t, permissions["contents"], "permissions.contents"); got != "read" {
			t.Fatalf("%s permissions contents = %q", name, got)
		}
		if containsKey(doc, "secrets") {
			t.Fatalf("%s declares secrets", name)
		}
	}
	for repo := range expected {
		if !seen[repo] {
			t.Fatalf("workflow pins do not use %s", repo)
		}
	}

	self := workflows["self"]
	for _, tc := range []struct {
		name string
		old  string
		new  string
	}{
		{"unpinned checkout", "actions/checkout@v7", "actions/checkout@main"},
		{"wrong checkout major", "actions/checkout@v7", "actions/checkout@v6"},
		{"moving upload ref", "actions/upload-artifact@v7", "actions/upload-artifact@main"},
	} {
		t.Run("self "+tc.name, func(t *testing.T) {
			broken := replaceOnce(t, self, tc.old, tc.new)
			if err := ValidateSelfWorkflow([]byte(broken)); err == nil {
				t.Fatalf("ValidateSelfWorkflow accepted %s", tc.name)
			}
		})
	}

	reusable := workflows["reusable"]
	for _, tc := range []struct {
		name string
		old  string
		new  string
	}{
		{"write permission", "permissions:\n  contents: read", "permissions:\n  contents: write"},
		{"secrets block", "permissions:\n  contents: read", "permissions:\n  contents: read\nsecrets:\n  token: value"},
	} {
		t.Run("reusable "+tc.name, func(t *testing.T) {
			broken := replaceOnce(t, reusable, tc.old, tc.new)
			if err := ValidateReusableWorkflow([]byte(broken)); err == nil {
				t.Fatalf("ValidateReusableWorkflow accepted %s", tc.name)
			}
		})
	}
}

func collectUses(value any) []string {
	var uses []string
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if key == "uses" {
				if text, ok := item.(string); ok {
					uses = append(uses, text)
				}
				continue
			}
			uses = append(uses, collectUses(item)...)
		}
	case []any:
		for _, item := range typed {
			uses = append(uses, collectUses(item)...)
		}
	}
	return uses
}

func containsKey(value any, key string) bool {
	switch typed := value.(type) {
	case map[string]any:
		if _, ok := typed[key]; ok {
			return true
		}
		for _, item := range typed {
			if containsKey(item, key) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if containsKey(item, key) {
				return true
			}
		}
	}
	return false
}

func TestReusableWorkflowMergesAllSixTargets(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	if err := ValidateReusableWorkflow([]byte(reusable)); err != nil {
		t.Fatalf("ValidateReusableWorkflow rejected the committed workflow: %v", err)
	}
	doc := decodeTestYAML(t, []byte(reusable))
	got := workflowMatrix(t, doc)
	want := expectedWorkflowMatrix()
	if len(got) != len(want) {
		t.Fatalf("matrix has %d targets, want %d", len(got), len(want))
	}
	for runner, platform := range want {
		if got[runner] != platform {
			t.Fatalf("matrix runner %s = %+v, want %+v", runner, got[runner], platform)
		}
	}

	jobs := workflowJobs(t, doc)
	merge := testMap(t, jobs[CoverageMergeJobID], CoverageMergeJobID)
	needs := testList(t, merge["needs"], "coverage-merge.needs")
	if len(needs) != 1 || testString(t, needs[0], "needs[0]") != CoverageJobID {
		t.Fatalf("coverage-merge needs = %v, want [%s]", needs, CoverageJobID)
	}

	missing := replaceOnce(t, reusable, "          - runner: windows-11-arm\n            goos: windows\n            goarch: arm64\n", "")
	if err := ValidateReusableWorkflow([]byte(missing)); err == nil {
		t.Fatal("ValidateReusableWorkflow accepted a missing native target")
	}

	duplicate := replaceOnce(t, reusable, "runner: macos-15-intel", "runner: macos-15")
	if err := ValidateReusableWorkflow([]byte(duplicate)); err == nil {
		t.Fatal("ValidateReusableWorkflow accepted a duplicate platform")
	}

	wrong := replaceOnce(t, reusable, "runner: windows-11-arm", "runner: windows-2022")
	if err := ValidateReusableWorkflow([]byte(wrong)); err == nil {
		t.Fatal("ValidateReusableWorkflow accepted an unknown runner label")
	}

	noNeeds := replaceOnce(t, reusable, "    needs: ["+CoverageJobID+"]", "    needs: []")
	if err := ValidateReusableWorkflow([]byte(noNeeds)); err == nil {
		t.Fatal("ValidateReusableWorkflow accepted a merge job without the matrix dependency")
	}
}

func TestCoverageMergeJobIsMandatory(t *testing.T) {
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	if err := ValidateSelfWorkflow([]byte(self)); err != nil {
		t.Fatalf("ValidateSelfWorkflow rejected the committed workflow: %v", err)
	}
	selfDoc := decodeTestYAML(t, []byte(self))
	if got := workflowMatrix(t, selfDoc); len(got) != len(expectedWorkflowMatrix()) {
		t.Fatalf("self matrix has %d targets", len(got))
	}

	noMerge := replaceJob(t, self, CoverageMergeJobID)
	if err := ValidateSelfWorkflow([]byte(noMerge)); err == nil {
		t.Fatal("ValidateSelfWorkflow accepted a workflow without coverage-merge")
	}

	noNeeds := replaceOnce(t, self, "    needs: ["+CoverageJobID+"]", "    needs: []")
	if err := ValidateSelfWorkflow([]byte(noNeeds)); err == nil {
		t.Fatal("ValidateSelfWorkflow accepted coverage-merge without the matrix dependency")
	}

	noUpload := replaceOnce(t, self, "      - name: Upload coverage reports", "      - name: Upload coverage reports\n        if: false")
	if err := ValidateSelfWorkflow([]byte(noUpload)); err == nil {
		t.Fatal("ValidateSelfWorkflow accepted a disabled coverage upload")
	}
}

func replaceJob(t *testing.T, workflow, jobID string) string {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	start := -1
	for index, line := range lines {
		if line == "  "+jobID+":" {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("workflow does not contain job %q", jobID)
	}
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "  ") && !strings.HasPrefix(lines[index], "    ") && strings.HasSuffix(lines[index], ":") {
			end = index
			break
		}
	}
	return strings.Join(append(append([]string{}, lines[:start]...), lines[end:]...), "\n")
}

func TestCoverageWorkflowUploadsExactReports(t *testing.T) {
	for _, rel := range []string{"ci.yml", "reusable-go-ci.yml"} {
		text := readFixture(t, filepath.Join(".github", "workflows", rel))
		doc := decodeTestYAML(t, []byte(text))
		jobs := workflowJobs(t, doc)
		coverageSteps := workflowSteps(t, testMap(t, jobs[CoverageJobID], CoverageJobID), "coverage.steps")
		upload := stepAnyUsing(t, coverageSteps, "actions/upload-artifact@v7")
		with := testMap(t, upload["with"], "upload.with")
		if got := testString(t, with["name"], "upload.name"); got != "coverage-${{ matrix.goos }}-${{ matrix.goarch }}" {
			t.Fatalf("%s upload name = %q", rel, got)
		}
		path := testString(t, with["path"], "upload.path")
		lines := strings.Split(strings.TrimSpace(path), "\n")
		sort.Strings(lines)
		if strings.Join(lines, "\n") != "coverage/inventory.json\ncoverage/report.json" {
			t.Fatalf("%s uploads %q, want exactly inventory.json and report.json", rel, path)
		}
		if got := testString(t, with["if-no-files-found"], "upload.if-no-files-found"); got != "error" {
			t.Fatalf("%s upload if-no-files-found = %q", rel, got)
		}

		mergeSteps := workflowSteps(t, testMap(t, jobs[CoverageMergeJobID], CoverageMergeJobID), "merge.steps")
		download := stepAnyUsing(t, mergeSteps, "actions/download-artifact@v8")
		downloadWith := testMap(t, download["with"], "download.with")
		if got := testString(t, downloadWith["pattern"], "download.pattern"); got != "coverage-*" {
			t.Fatalf("%s download pattern = %q", rel, got)
		}
		downloadPath := testString(t, downloadWith["path"], "download.path")
		if !strings.HasPrefix(downloadPath, "${{ runner.temp }}/") {
			t.Fatalf("%s downloads artifacts inside the checkout: %q", rel, downloadPath)
		}
		if got, ok := downloadWith["merge-multiple"].(bool); ok && got {
			t.Fatalf("%s merges artifacts into one directory", rel)
		}
	}
}

func stepAnyUsing(t *testing.T, steps []any, use string) map[string]any {
	t.Helper()
	for _, raw := range steps {
		step := testMap(t, raw, "step")
		if got, ok := step["uses"].(string); ok && got == use {
			return step
		}
	}
	t.Fatalf("no step using %s", use)
	return nil
}

func TestJustfileUsesCheckedInGate(t *testing.T) {
	justfile := readFixture(t, "justfile")
	if strings.Contains(justfile, "github.com/outelier/core/cmd/covergate@") {
		t.Fatal("core justfile must not depend on its own published module")
	}
	if !strings.Contains(justfile, "go run ./cmd/covergate collect --out coverage") {
		t.Fatal("core justfile must use the checked-in covergate collector")
	}
	broken := replaceOnce(t, justfile, "go run ./cmd/covergate collect --out coverage", "go run github.com/outelier/core/cmd/covergate@v0.1.0 collect --out coverage")
	if err := ValidateJustfile([]byte(broken)); err == nil {
		t.Fatal("ValidateJustfile accepted a self-dependency")
	}
}

func TestJustfileCoverageIsMandatory(t *testing.T) {
	justfile := readFixture(t, "justfile")
	if err := ValidateJustfile([]byte(justfile)); err != nil {
		t.Fatalf("ValidateJustfile rejected the committed justfile: %v", err)
	}

	noop := replaceOnce(t, justfile, "go run ./cmd/covergate collect --out coverage", "echo coverage skipped")
	if err := ValidateJustfile([]byte(noop)); err == nil {
		t.Fatal("ValidateJustfile accepted a no-op coverage recipe")
	}

	noCollect := replaceOnce(t, justfile, "go run ./cmd/covergate collect --out coverage", "go test ./...")
	if err := ValidateJustfile([]byte(noCollect)); err == nil {
		t.Fatal("ValidateJustfile accepted coverage without the collector")
	}

	noCheck := replaceOnce(t, justfile, "check: lint coverage", "check: lint")
	if err := ValidateJustfile([]byte(noCheck)); err == nil {
		t.Fatal("ValidateJustfile accepted check without coverage")
	}

	fakeCheck := replaceOnce(t, justfile, "check: lint coverage", "check: lint\n    echo just coverage")
	if err := ValidateJustfile([]byte(fakeCheck)); err == nil {
		t.Fatal("ValidateJustfile accepted an echoed fake coverage dependency")
	}

	noReports := replaceOnce(t, justfile, "go run ./cmd/covergate collect --out coverage", "go run ./cmd/covergate collect")
	if err := ValidateJustfile([]byte(noReports)); err == nil {
		t.Fatal("ValidateJustfile accepted collection without an output directory")
	}
}

func TestJustfileRecipesAreWindowsCompatible(t *testing.T) {
	justfile := readFixture(t, "justfile")
	if err := ValidateJustfile([]byte(justfile)); err != nil {
		t.Fatalf("ValidateJustfile rejected the committed justfile: %v", err)
	}
	broken := replaceOnce(t, justfile, "go run ./cmd/covergate collect --out coverage", "rm -rf coverage && go run ./cmd/covergate collect --out coverage")
	if err := ValidateJustfile([]byte(broken)); err == nil {
		t.Fatal("ValidateJustfile accepted a POSIX-only recipe")
	}
}

func TestModuleTagCanonicalSyntax(t *testing.T) {
	valid := []string{
		"v0.1.0",
		"v1.2.3",
		"v0.1.0-rc.1",
		"v0.1.0-0.3.7",
		"v0.1.0-x.7.z.92",
		"v0.1.0-alpha-1",
	}
	for _, tag := range valid {
		if err := validateModuleTag(tag); err != nil {
			t.Fatalf("validateModuleTag(%q) = %v, want nil", tag, err)
		}
	}
	invalid := []string{
		"v0.1.0+build",
		"v0.1.0-alpha+beta",
		"v0.1.0-01",
		"v0.1.0-01.alpha",
		"v0.1.0-alpha..1",
		"v0.1.0-.alpha",
		"v0.1.0-alpha.",
		"v0.1.0-",
		"v0",
		"v0.1",
		"v01.2.3",
		"v1.02.3",
		"v1.2.03",
		"0123456789abcdef0123456789abcdef01234567",
		"0123456789ABCDEF0123456789ABCDEF01234567",
		"A" + strings.Repeat("-", 39),
		"main",
		"latest",
	}
	for _, tag := range invalid {
		if err := validateModuleTag(tag); err == nil {
			t.Fatalf("validateModuleTag(%q) accepted a non-canonical tag", tag)
		}
	}

	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	if !strings.Contains(reusable, canonicalModuleTagPattern.String()) {
		t.Fatalf("reusable workflow input check must embed the canonical module-tag pattern %q", canonicalModuleTagPattern.String())
	}
}

func TestCoverageCommandsAreExact(t *testing.T) {
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	selfLine := `go run ./cmd/covergate merge --reports "$COVERAGE_REPORTS"`
	selfNearMisses := map[string]string{
		"or true mask":      selfLine + " || true",
		"echo prefix":       "echo " + selfLine,
		"if false wrapper":  "if false; then " + selfLine + "; fi",
		"exit mask":         selfLine + "\n          exit 0",
		"wrong reports var": `go run ./cmd/covergate merge --reports "$COVERAGE_REPORTS "`,
		"wrong tool path":   `go run ./cmd/other merge --reports "$COVERAGE_REPORTS"`,
	}
	for name, replacement := range selfNearMisses {
		t.Run("self "+name, func(t *testing.T) {
			broken := replaceOnce(t, self, selfLine, replacement)
			if err := ValidateSelfWorkflow([]byte(broken)); err == nil {
				t.Fatalf("ValidateSelfWorkflow accepted a near-miss merge command: %s", name)
			}
		})
	}
	t.Run("self approved check line", func(t *testing.T) {
		withCheck := replaceOnce(t, self, selfLine, "test -d \"$COVERAGE_REPORTS\"\n          "+selfLine)
		if err := ValidateSelfWorkflow([]byte(withCheck)); err != nil {
			t.Fatalf("ValidateSelfWorkflow rejected an approved check line: %v", err)
		}
	})
	t.Run("self piped check line", func(t *testing.T) {
		withPipe := replaceOnce(t, self, selfLine, "test -d \"$COVERAGE_REPORTS\" | cat\n          "+selfLine)
		err := ValidateSelfWorkflow([]byte(withPipe))
		if err == nil {
			t.Fatal("ValidateSelfWorkflow accepted a piped check line")
		}
		want := "covergate: coverage-merge contains unexpected command "
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("piped check line error = %v, want %q", err, want+"\"test -d ... | cat\"")
		}
	})

	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	reusableLine := `go run github.com/outelier/core/cmd/covergate@"${INPUT_CORE_REF}" merge --reports "$COVERAGE_REPORTS"`
	reusableNearMisses := map[string]string{
		"local tool":        `go run ./cmd/covergate merge --reports "$COVERAGE_REPORTS"`,
		"or true mask":      reusableLine + " || true",
		"echo prefix":       "echo " + reusableLine,
		"if false wrapper":  "if false; then " + reusableLine + "; fi",
		"exit mask":         reusableLine + "\n          exit 0",
		"wrong reports var": `go run github.com/outelier/core/cmd/covergate@"${INPUT_CORE_REF}" merge --reports "$COVERAGE_REPORTS "`,
	}
	for name, replacement := range reusableNearMisses {
		t.Run("reusable "+name, func(t *testing.T) {
			broken := replaceOnce(t, reusable, reusableLine, replacement)
			if err := ValidateReusableWorkflow([]byte(broken)); err == nil {
				t.Fatalf("ValidateReusableWorkflow accepted a near-miss merge command: %s", name)
			}
		})
	}

	justfile := readFixture(t, "justfile")
	coverageLine := "go run ./cmd/covergate collect --out coverage"
	justNearMisses := map[string]string{
		"echo extra":       coverageLine + "\n    echo done",
		"or true mask":     coverageLine + " || true",
		"if false wrapper": "if false; then " + coverageLine + "; fi",
		"exit mask":        coverageLine + " && exit 0",
	}
	for name, replacement := range justNearMisses {
		t.Run("justfile "+name, func(t *testing.T) {
			broken := replaceOnce(t, justfile, coverageLine, replacement)
			if err := ValidateJustfile([]byte(broken)); err == nil {
				t.Fatalf("ValidateJustfile accepted a near-miss coverage command: %s", name)
			}
		})
	}
}

func TestCoverageMergeRunsAfterMatrixFailures(t *testing.T) {
	for _, workflow := range []struct {
		name     string
		validate func([]byte) error
		path     string
	}{
		{name: "self", validate: ValidateSelfWorkflow, path: filepath.Join(".github", "workflows", "ci.yml")},
		{name: "reusable", validate: ValidateReusableWorkflow, path: filepath.Join(".github", "workflows", "reusable-go-ci.yml")},
	} {
		t.Run(workflow.name, func(t *testing.T) {
			text := readFixture(t, workflow.path)
			if err := workflow.validate([]byte(text)); err != nil {
				t.Fatalf("validator rejected committed workflow: %v", err)
			}
			doc := decodeTestYAML(t, []byte(text))
			merge := testMap(t, workflowJobs(t, doc)[CoverageMergeJobID], CoverageMergeJobID)
			if got := testString(t, merge["if"], "coverage-merge if"); got != "${{ !cancelled() }}" {
				t.Fatalf("coverage-merge if = %q, want ${{ !cancelled() }}", got)
			}

			cases := map[string]string{
				"missing condition":           replaceOnce(t, text, "    if: ${{ !cancelled() }}\n", ""),
				"always condition":            replaceOnce(t, text, "    if: ${{ !cancelled() }}", "    if: ${{ always() }}"),
				"wrong result env":            replaceOnce(t, text, "          MATRIX_RESULT: ${{ needs.coverage.result }}", "          MATRIX_RESULT: ${{ github.sha }}"),
				"exit mask":                   replaceOnce(t, text, "echo \"coverage matrix result was $MATRIX_RESULT\" >&2\n            exit 1", "echo \"coverage matrix result was $MATRIX_RESULT\" >&2\n            exit 0"),
				"missing artifact check":      replaceOnce(t, text, "linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64", "linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64"),
				"missing guard step":          replaceOnce(t, text, "      - name: Require successful coverage matrix", "      - name: Skipped guard"),
				"guard step if false":         replaceOnce(t, text, "      - name: Require successful coverage matrix\n        shell: bash", "      - name: Require successful coverage matrix\n        if: false\n        shell: bash"),
				"guard step continue false":   replaceOnce(t, text, "      - name: Require successful coverage matrix\n        shell: bash", "      - name: Require successful coverage matrix\n        continue-on-error: false\n        shell: bash"),
				"merge step if false":         replaceOnce(t, text, "      - name: Verify six-platform coverage\n        shell: bash", "      - name: Verify six-platform coverage\n        if: false\n        shell: bash"),
				"merge step continue false":   replaceOnce(t, text, "      - name: Verify six-platform coverage\n        shell: bash", "      - name: Verify six-platform coverage\n        continue-on-error: false\n        shell: bash"),
				"quality gate if false":       replaceOnce(t, text, "      - name: Run quality gates", "      - name: Run quality gates\n        if: false"),
				"quality gate continue false": replaceOnce(t, text, "      - name: Run quality gates", "      - name: Run quality gates\n        continue-on-error: false"),
			}
			for name, broken := range cases {
				t.Run(name, func(t *testing.T) {
					if err := workflow.validate([]byte(broken)); err == nil {
						t.Fatalf("validator accepted a broken merge guard: %s", name)
					}
				})
			}
		})
	}
}

func TestWorkflowsRejectExtraJobs(t *testing.T) {
	extra := "  extra:\n    runs-on: ubuntu-24.04\n    permissions:\n      contents: write\n    steps:\n      - uses: actions/checkout@main\n"
	for _, workflow := range []struct {
		name     string
		validate func([]byte) error
		path     string
	}{
		{name: "self", validate: ValidateSelfWorkflow, path: filepath.Join(".github", "workflows", "ci.yml")},
		{name: "reusable", validate: ValidateReusableWorkflow, path: filepath.Join(".github", "workflows", "reusable-go-ci.yml")},
	} {
		t.Run(workflow.name, func(t *testing.T) {
			text := readFixture(t, workflow.path)
			if err := workflow.validate([]byte(text + extra)); err == nil {
				t.Fatal("validator accepted an extra write/unpinned job")
			}
		})
	}
}

// workflowCoverageMutation is one non-vacuous document mutation. text replaces
// the whole fixture, jobs replaces everything from the jobs header, and
// old/new is a single replaceOnce edit. Every case asserts that the mutation
// changed the document and that validation reports the named diagnostic.
type workflowCoverageMutation struct {
	name string
	old  string
	new  string
	text string
	jobs string
	want string
}

func workflowCoverageApply(t *testing.T, fixture string, mutation workflowCoverageMutation) string {
	t.Helper()
	switch {
	case mutation.text != "":
		if mutation.text == fixture {
			t.Fatalf("%s did not replace the fixture", mutation.name)
		}
		return mutation.text
	case mutation.jobs != "":
		marker := "\njobs:\n"
		index := strings.Index(fixture, marker)
		if index < 0 {
			t.Fatalf("%s has no jobs section to replace", mutation.name)
		}
		mutated := fixture[:index] + marker + mutation.jobs
		if mutated == fixture {
			t.Fatalf("%s did not change the jobs section", mutation.name)
		}
		return mutated
	default:
		if mutation.old == "" || mutation.old == mutation.new {
			t.Fatalf("%s has an empty or no-op replacement", mutation.name)
		}
		mutated := replaceOnce(t, fixture, mutation.old, mutation.new)
		if mutated == fixture {
			t.Fatalf("%s did not change the fixture", mutation.name)
		}
		return mutated
	}
}

func workflowCoverageReject(t *testing.T, validate func([]byte) error, fixture string, mutations []workflowCoverageMutation) {
	t.Helper()
	if err := validate([]byte(fixture)); err != nil {
		t.Fatalf("validator rejected the unmutated fixture: %v", err)
	}
	for _, mutation := range mutations {
		mutation := mutation
		t.Run(mutation.name, func(t *testing.T) {
			if mutation.want == "" {
				t.Fatalf("%s has no diagnostic target", mutation.name)
			}
			broken := workflowCoverageApply(t, fixture, mutation)
			err := validate([]byte(broken))
			if err == nil {
				t.Fatalf("%s was accepted", mutation.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(mutation.want)) {
				t.Fatalf("%s error = %v, want %q", mutation.name, err, mutation.want)
			}
		})
	}
}

func workflowCoverageAccept(t *testing.T, validate func([]byte) error, fixture string, mutation workflowCoverageMutation) {
	t.Helper()
	if err := validate([]byte(fixture)); err != nil {
		t.Fatalf("validator rejected the unmutated fixture: %v", err)
	}
	t.Run(mutation.name, func(t *testing.T) {
		broken := workflowCoverageApply(t, fixture, mutation)
		if err := validate([]byte(broken)); err != nil {
			t.Fatalf("%s was rejected: %v", mutation.name, err)
		}
	})
}

const workflowCoverageMatrix = `    strategy:
      fail-fast: false
      matrix:
        include:
          - runner: ubuntu-24.04
            goos: linux
            goarch: amd64
          - runner: ubuntu-24.04-arm
            goos: linux
            goarch: arm64
          - runner: macos-15-intel
            goos: darwin
            goarch: amd64
          - runner: macos-15
            goos: darwin
            goarch: arm64
          - runner: windows-2025
            goos: windows
            goarch: amd64
          - runner: windows-11-arm
            goos: windows
            goarch: arm64
`

const workflowCoverageReusableHeader = `name: Reusable Go CI

on:
  workflow_call:
    inputs:
      go-version:
        description: Exact Go toolchain version for the calling repository.
        required: true
        type: string
      core-ref:
        description: Exact core module tag that pins the covergate CLI.
        required: true
        type: string

permissions:
  contents: read
`

func workflowCoverageJobs(coverageBody string) string {
	return "  coverage:\n" + coverageBody + "  coverage-merge: {}\n"
}

func TestCoverageReusableHeaderRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "invalid yaml",
			old:  "name: Reusable Go CI",
			new:  "name: [Reusable Go CI",
			want: "decode workflow yaml",
		},
		{
			name: "name not a string",
			old:  "name: Reusable Go CI",
			new:  "name: 42",
			want: "workflow name must be a string",
		},
		{
			name: "continue on error",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  contents: read\ncontinue-on-error: true",
			want: "must not continue on error",
		},
		{
			name: "missing permissions",
			old:  "\npermissions:\n  contents: read\n",
			new:  "\n",
			want: "must declare permissions: contents: read",
		},
		{
			name: "permissions not a mapping",
			old:  "permissions:\n  contents: read",
			new:  "permissions: read",
			want: "workflow permissions must be a mapping",
		},
		{
			name: "permissions without contents",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  actions: read",
			want: "must declare contents: read",
		},
		{
			name: "contents not a string",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  contents: [read]",
			want: "contents must be a string",
		},
		{
			name: "missing trigger block",
			text: "name: Reusable Go CI\npermissions:\n  contents: read\n",
			want: "must declare an on trigger",
		},
		{
			name: "trigger not a mapping",
			text: "name: Reusable Go CI\non: push\npermissions:\n  contents: read\n",
			want: "workflow on must be a mapping",
		},
		{
			name: "extra reusable trigger",
			old:  "on:\n  workflow_call:",
			new:  "on:\n  workflow_call:\n  push:",
			want: "workflow_call only",
		},
		{
			name: "missing workflow_call",
			old:  "  workflow_call:",
			new:  "  pull_request:",
			want: "must declare workflow_call",
		},
		{
			name: "workflow_call not a mapping",
			text: "name: Reusable Go CI\non:\n  workflow_call: text\npermissions:\n  contents: read\n",
			want: "workflow_call must be a mapping",
		},
		{
			name: "workflow_call without inputs",
			text: "name: Reusable Go CI\non:\n  workflow_call: {}\npermissions:\n  contents: read\n",
			want: "must declare workflow_call inputs",
		},
		{
			name: "workflow_call inputs not a mapping",
			text: "name: Reusable Go CI\non:\n  workflow_call:\n    inputs: text\npermissions:\n  contents: read\n",
			want: "workflow_call inputs must be a mapping",
		},
		{
			name: "extra workflow_call input",
			old:  "      core-ref:\n        description: Exact core module tag that pins the covergate CLI.\n        required: true\n        type: string",
			new:  "      core-ref:\n        description: Exact core module tag that pins the covergate CLI.\n        required: true\n        type: string\n      extra:\n        description: Extra input.\n        required: true\n        type: string",
			want: "exactly go-version and core-ref",
		},
		{
			name: "missing named input",
			old:  "      core-ref:",
			new:  "      core_ref:",
			want: "workflow_call input core-ref is missing",
		},
		{
			name: "input not a mapping",
			text: "name: Reusable Go CI\non:\n  workflow_call:\n    inputs:\n      go-version: text\n      core-ref: text\npermissions:\n  contents: read\n",
			want: "workflow_call input go-version must be a mapping",
		},
		{
			name: "required not a boolean",
			old:  "        required: true",
			new:  "        required: \"yes\"",
			want: "required must be a boolean",
		},
		{
			name: "required input disabled",
			old:  "        required: true",
			new:  "        required: false",
			want: "must be required",
		},
		{
			name: "input type not a string",
			old:  "        type: string",
			new:  "        type: [string]",
			want: "type must be a string",
		},
		{
			name: "input type is not string",
			old:  "        type: string",
			new:  "        type: number",
			want: "type = \"number\", want string",
		},
		{
			name: "input declares a default",
			old:  "        type: string",
			new:  "        type: string\n        default: \"1.27.5\"",
			want: "must not declare a default",
		},
		{
			name: "description not a string",
			old:  "        description: Exact Go toolchain version for the calling repository.",
			new:  "        description: [Exact]",
			want: "description must be a string",
		},
		{
			name: "blank description",
			old:  "        description: Exact Go toolchain version for the calling repository.",
			new:  "        description: \"   \"",
			want: "must have a description",
		},
		{
			name: "jobs not a mapping",
			text: workflowCoverageReusableHeader + "jobs: []\n",
			want: "workflow jobs must be a mapping",
		},
		{
			name: "missing coverage job",
			jobs: "  coverage-merge: {}\n",
			want: "missing the coverage job",
		},
	})
}

func TestCoverageSelfHeaderRejections(t *testing.T) {
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	workflowCoverageReject(t, ValidateSelfWorkflow, self, []workflowCoverageMutation{
		{
			name: "invalid yaml",
			old:  "name: CI",
			new:  "name: [CI",
			want: "decode workflow yaml",
		},
		{
			name: "missing push trigger",
			old:  "  push:\n",
			new:  "",
			want: "self workflow must run on push",
		},
		{
			name: "unexpected trigger",
			old:  "  workflow_dispatch:",
			new:  "  workflow_dispatch:\n  schedule:",
			want: "unexpected triggers",
		},
	})
}

func TestCoverageCoverageStepRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "checkout with not a mapping",
			old:  "      - name: Checkout consumer\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}",
			new:  "      - name: Checkout consumer\n        uses: actions/checkout@v7\n        with: text",
			want: "coverage checkout with must be a mapping",
		},
		{
			name: "checkout repository not a string",
			old:  "          repository: ${{ github.repository }}",
			new:  "          repository: [x]",
			want: "checkout repository must be a string",
		},
		{
			name: "checkout repository mismatch",
			old:  "          repository: ${{ github.repository }}",
			new:  "          repository: ${{ github.head_ref }}",
			want: "repository = \"${{ github.head_ref }}\", want ${{ github.repository }}",
		},
		{
			name: "checkout ref not a string",
			old:  "          ref: ${{ github.sha }}",
			new:  "          ref: [x]",
			want: "checkout ref must be a string",
		},
		{
			name: "checkout ref mismatch",
			old:  "          ref: ${{ github.sha }}",
			new:  "          ref: ${{ github.ref }}",
			want: "ref = \"${{ github.ref }}\", want ${{ github.sha }}",
		},
		{
			name: "checkout declares path",
			old:  "          ref: ${{ github.sha }}",
			new:  "          ref: ${{ github.sha }}\n          path: sub",
			want: "must not set path",
		},
		{
			name: "setup-go with not a mapping",
			old:  "      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false",
			new:  "      - name: Set up Go\n        uses: actions/setup-go@v7\n        with: text",
			want: "setup-go with must be a mapping",
		},
		{
			name: "setup-go without go-version",
			old:  "          go-version: ${{ inputs.go-version }}\n",
			new:  "",
			want: "setup-go must declare go-version",
		},
		{
			name: "setup-go go-version not a string",
			old:  "          go-version: ${{ inputs.go-version }}",
			new:  "          go-version: 1.27",
			want: "setup-go go-version must be a string",
		},
		{
			name: "setup-go go-version mismatch",
			old:  "          go-version: ${{ inputs.go-version }}",
			new:  "          go-version: \"1.27.5\"",
			want: "setup-go go-version = \"1.27.5\", want \"${{ inputs.go-version }}\"",
		},
		{
			name: "setup-go cache not a boolean",
			old:  "          cache: false",
			new:  "          cache: \"no\"",
			want: "setup-go cache must be a boolean",
		},
		{
			name: "setup-go cache enabled",
			old:  "          cache: false",
			new:  "          cache: true",
			want: "must disable module caching",
		},
		{
			name: "setup-go cache omitted",
			old:  "          go-version: ${{ inputs.go-version }}\n          cache: false",
			new:  "          go-version: ${{ inputs.go-version }}",
			want: "setup-go must declare cache: false",
		},
		{
			name: "setup-just with not a mapping",
			old:  "      - name: Set up just\n        uses: extractions/setup-just@v4\n        with:\n          just-version: \"1.59.0\"",
			new:  "      - name: Set up just\n        uses: extractions/setup-just@v4\n        with: text",
			want: "setup-just with must be a mapping",
		},
		{
			name: "just-version not a string",
			old:  "          just-version: \"1.59.0\"",
			new:  "          just-version: [1.59.0]",
			want: "setup-just just-version must be a string",
		},
		{
			name: "just-version mismatch",
			old:  "          just-version: \"1.59.0\"",
			new:  "          just-version: \"1.58.0\"",
			want: "just-version = \"1.58.0\", want \"1.59.0\"",
		},
		{
			name: "upload if not success",
			old:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7",
			new:  "      - name: Upload coverage reports\n        if: ${{ always() }}\n        uses: actions/upload-artifact@v7",
			want: "coverage upload must run only on success",
		},
		{
			name: "upload with not a mapping",
			old:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7\n        with:\n          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}\n          path: |\n            coverage/inventory.json\n            coverage/report.json\n          if-no-files-found: error\n          retention-days: 1",
			new:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7\n        with: text",
			want: "upload with must be a mapping",
		},
		{
			name: "upload name not a string",
			old:  "          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}",
			new:  "          name: [coverage]",
			want: "upload name must be a string",
		},
		{
			name: "upload name mismatch",
			old:  "          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}",
			new:  "          name: coverage-reports",
			want: "upload name = \"coverage-reports\", want",
		},
		{
			name: "upload path not a string",
			old:  "          path: |\n            coverage/inventory.json\n            coverage/report.json",
			new:  "          path: 42",
			want: "upload path must be a string",
		},
		{
			name: "upload path has wrong report",
			old:  "            coverage/report.json\n",
			new:  "            coverage/other.json\n",
			want: "want exactly coverage/inventory.json and coverage/report.json",
		},
		{
			name: "upload if-no-files not a string",
			old:  "          if-no-files-found: error",
			new:  "          if-no-files-found: [error]",
			want: "upload if-no-files-found must be a string",
		},
		{
			name: "upload if-no-files mismatch",
			old:  "          if-no-files-found: error",
			new:  "          if-no-files-found: warn",
			want: "if-no-files-found = \"warn\", want error",
		},
	})
}

func TestCoverageDownloadAndActionPinRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	workflowCoverageSteps := func(body string) string {
		return workflowCoverageJobs("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n" + body)
	}
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "download with not a mapping",
			old:  "      - name: Download coverage reports\n        uses: actions/download-artifact@v8\n        with:\n          pattern: coverage-*\n          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false",
			new:  "      - name: Download coverage reports\n        uses: actions/download-artifact@v8\n        with: text",
			want: "download with must be a mapping",
		},
		{
			name: "download pattern not a string",
			old:  "          pattern: coverage-*",
			new:  "          pattern: [coverage-*]",
			want: "download pattern must be a string",
		},
		{
			name: "download pattern mismatch",
			old:  "          pattern: coverage-*",
			new:  "          pattern: coverage",
			want: "download pattern = \"coverage\", want coverage-*",
		},
		{
			name: "download path not a string",
			old:  "          path: ${{ runner.temp }}/coverage-reports",
			new:  "          path: 42",
			want: "download path must be a string",
		},
		{
			name: "download path inside checkout",
			old:  "          path: ${{ runner.temp }}/coverage-reports",
			new:  "          path: coverage",
			want: "outside the checkout",
		},
		{
			name: "download merge-multiple not a boolean",
			old:  "          merge-multiple: false",
			new:  "          merge-multiple: \"no\"",
			want: "download merge-multiple must be a boolean",
		},
		{
			name: "download merge-multiple enabled",
			old:  "          merge-multiple: false",
			new:  "          merge-multiple: true",
			want: "must preserve the six platform directories",
		},
		{
			name: "unknown action without version",
			jobs: workflowCoverageSteps("      - uses: example/action\n"),
			want: "is not pinned to a version",
		},
		{
			name: "unknown action with empty ref",
			jobs: workflowCoverageSteps("      - uses: \"example/action@\"\n"),
			want: "is not pinned to a version",
		},
		{
			name: "unknown action uses unstable tag",
			jobs: workflowCoverageSteps("      - uses: example/action@latest\n"),
			want: "must use a stable version tag",
		},
		{
			name: "reusable run clones core source",
			old:  "        run: just check",
			new:  "        run: git clone https://github.com/outelier/core.git",
			want: "must not clone core source",
		},
		{
			name: "guard env not a mapping",
			old:  "        env:\n          MATRIX_RESULT: ${{ needs.coverage.result }}\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports",
			new:  "        env: text",
			want: "step env must be a mapping",
		},
		{
			name: "guard env value not a string",
			old:  "          MATRIX_RESULT: ${{ needs.coverage.result }}",
			new:  "          MATRIX_RESULT: [success]",
			want: "step env MATRIX_RESULT must be a string",
		},
	})
	workflowCoverageAccept(t, ValidateReusableWorkflow, reusable, workflowCoverageMutation{
		name: "pinned unknown action is allowed",
		old:  "      - name: Run quality gates",
		new:  "      - uses: example/action@v1.2.3\n      - name: Run quality gates",
	})
	workflowCoverageReject(t, ValidateSelfWorkflow, readFixture(t, filepath.Join(".github", "workflows", "ci.yml")), []workflowCoverageMutation{
		{
			name: "merge command disappears",
			old:  "        run: |\n          set -euo pipefail\n          go run ./cmd/covergate merge --reports \"$COVERAGE_REPORTS\"",
			new:  "        run: |\n          set -euo pipefail",
			want: "must contain exactly",
		},
	})
}

func TestCoverageMergeOrderRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	guard := "      - name: Require successful coverage matrix\n        shell: bash\n        env:\n          MATRIX_RESULT: ${{ needs.coverage.result }}\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports\n        run: |\n          set -euo pipefail\n          if [ \"$MATRIX_RESULT\" != \"success\" ]; then\n            echo \"coverage matrix result was $MATRIX_RESULT\" >&2\n            exit 1\n          fi\n          for platform in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64; do\n            test -f \"$COVERAGE_REPORTS/coverage-$platform/inventory.json\"\n            test -f \"$COVERAGE_REPORTS/coverage-$platform/report.json\"\n          done\n"
	merge := "      - name: Verify six-platform coverage\n        shell: bash\n        env:\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports\n          INPUT_CORE_REF: ${{ inputs.core-ref }}\n        run: |\n          set -euo pipefail\n          go run github.com/outelier/core/cmd/covergate@\"${INPUT_CORE_REF}\" merge --reports \"$COVERAGE_REPORTS\"\n"
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "merge steps out of order",
			old:  guard + merge,
			new:  merge + guard,
			want: "coverage-merge steps are out of order",
		},
	})
}

func TestCoverageDirectGuards(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	workflowCoverageReject(t, func(data []byte) error {
		doc := decodeTestYAML(t, data)
		jobs := workflowJobs(t, doc)
		return validateCoverageJob(doc, jobs, true)
	}, reusable, []workflowCoverageMutation{
		{
			name: "coverage job continues on error",
			text: "jobs:\n  coverage:\n    continue-on-error: true\n",
			want: "coverage job must not continue on error",
		},
		{
			name: "coverage step continues on error",
			text: "jobs:\n" + workflowCoverageJobs("    runs-on: ${{ matrix.runner }}\n"+workflowCoverageMatrix+"    steps:\n      - continue-on-error: true\n"),
			want: "must not continue on error",
		},
	})
	workflowCoverageReject(t, func(data []byte) error {
		doc := decodeTestYAML(t, data)
		return validateMergeJob(doc, workflowJobs(t, doc)[CoverageMergeJobID], true)
	}, reusable, []workflowCoverageMutation{
		{
			name: "merge job continues on error",
			text: "jobs:\n  coverage-merge:\n    continue-on-error: true\n",
			want: "coverage-merge job must not continue on error",
		},
		{
			name: "merge step continues on error",
			text: "jobs:\n  coverage-merge:\n    if: ${{ !cancelled() }}\n    needs: [coverage]\n    steps:\n      - continue-on-error: true\n",
			want: "must not continue on error",
		},
	})
	for _, tc := range []struct {
		name string
		run  func() error
		want string
	}{
		{
			name: "checkout uses not a string",
			run:  func() error { return validateCheckoutStep(map[string]any{"uses": 42}, "coverage checkout") },
			want: "uses must be a string",
		},
		{
			name: "checkout uses wrong action",
			run: func() error {
				return validateCheckoutStep(map[string]any{"uses": "actions/checkout@v6"}, "coverage checkout")
			},
			want: "must use actions/checkout@v7",
		},
		{
			name: "workflow call declares secrets",
			run:  func() error { return validateWorkflowCall(map[string]any{"secrets": map[string]any{}}) },
			want: "must not declare secrets",
		},
		{
			name: "known action has wrong pin",
			run:  func() error { return validatePinnedAction("actions/checkout@v6", "test") },
			want: "want @v7",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatalf("%s was accepted", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("%s error = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
	if err := validateActionRef("example/action@v1.2.3", "test"); err != nil {
		t.Fatalf("validateActionRef rejected a stable version tag: %v", err)
	}
	if err := validatePinnedAction("actions/checkout@v7", "test"); err != nil {
		t.Fatalf("validatePinnedAction rejected the audited checkout pin: %v", err)
	}
}

func TestCoverageOptionalStepKeysAccepted(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	for _, mutation := range []workflowCoverageMutation{
		{
			name: "coverage job declares read permissions",
			old:  "  coverage:\n    name: coverage (${{ matrix.goos }}/${{ matrix.goarch }})",
			new:  "  coverage:\n    permissions:\n      contents: read\n    name: coverage (${{ matrix.goos }}/${{ matrix.goarch }})",
		},
		{
			name: "merge job declares read permissions",
			old:  "  coverage-merge:\n    name: coverage-merge",
			new:  "  coverage-merge:\n    permissions:\n      contents: read\n    name: coverage-merge",
		},
		{
			name: "upload accepts success condition",
			old:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7",
			new:  "      - name: Upload coverage reports\n        if: success()\n        uses: actions/upload-artifact@v7",
		},
		{
			name: "upload accepts wrapped success condition",
			old:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7",
			new:  "      - name: Upload coverage reports\n        if: ${{ success() }}\n        uses: actions/upload-artifact@v7",
		},
		{
			name: "download may omit merge-multiple",
			old:  "          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false",
			new:  "          path: ${{ runner.temp }}/coverage-reports",
		},
		{
			name: "merge step may use a pinned third-party action",
			old:  "      - name: Require successful coverage matrix",
			new:  "      - uses: example/action@v1.2.3\n      - name: Require successful coverage matrix",
		},
	} {
		mutation := mutation
		workflowCoverageAccept(t, ValidateReusableWorkflow, reusable, mutation)
	}
}

func TestCoverageCoverageJobStructureRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "duplicate coverage checkout",
			old:  "      - name: Set up Go",
			new:  "      - name: Second checkout\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n      - name: Set up Go",
			want: "more than one checkout",
		},
		{
			name: "duplicate coverage setup-go",
			old:  "      - name: Set up just",
			new:  "      - name: Second Go setup\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false\n      - name: Set up just",
			want: "more than one setup-go",
		},
		{
			name: "duplicate coverage setup-just",
			old:  "      - name: Run quality gates",
			new:  "      - name: Second just setup\n        uses: extractions/setup-just@v4\n        with:\n          just-version: \"1.59.0\"\n      - name: Run quality gates",
			want: "more than one setup-just",
		},
		{
			name: "duplicate coverage upload",
			old:  "  coverage-merge:",
			new:  "      - name: Second upload\n        uses: actions/upload-artifact@v7\n        with:\n          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}\n          path: |\n            coverage/inventory.json\n            coverage/report.json\n          if-no-files-found: error\n  coverage-merge:",
			want: "more than one artifact upload",
		},
		{
			name: "missing coverage upload",
			old:  "      - name: Upload coverage reports\n        uses: actions/upload-artifact@v7\n        with:\n          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}\n          path: |\n            coverage/inventory.json\n            coverage/report.json\n          if-no-files-found: error\n          retention-days: 1\n",
			new:  "",
			want: "requires checkout, setup-go, setup-just, just check, and artifact upload",
		},
		{
			name: "reusable input validation step missing",
			old:  "      - name: Validate inputs",
			new:  "      - name: Validate inputs first",
			want: "must validate inputs before use",
		},
		{
			name: "reusable input validation after setup-go",
			old:  "      - name: Validate inputs\n        shell: bash\n        env:\n          INPUT_GO_VERSION: ${{ inputs.go-version }}\n          INPUT_CORE_REF: ${{ inputs.core-ref }}\n        run: |\n          set -euo pipefail\n          if [[ ! \"$INPUT_GO_VERSION\" =~ ^[0-9]+\\.[0-9]+\\.[0-9]+$ ]]; then\n            echo \"go-version must be an exact Go toolchain version\" >&2\n            exit 1\n          fi\n          if [[ ! \"$INPUT_CORE_REF\" =~ ^v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$ ]]; then\n            echo \"core-ref must be an exact SemVer Go module tag\" >&2\n            exit 1\n          fi\n      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false",
			new:  "      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false\n      - name: Validate inputs\n        shell: bash\n        env:\n          INPUT_GO_VERSION: ${{ inputs.go-version }}\n          INPUT_CORE_REF: ${{ inputs.core-ref }}\n        run: |\n          set -euo pipefail\n          if [[ ! \"$INPUT_GO_VERSION\" =~ ^[0-9]+\\.[0-9]+\\.[0-9]+$ ]]; then\n            echo \"go-version must be an exact Go toolchain version\" >&2\n            exit 1\n          fi\n          if [[ ! \"$INPUT_CORE_REF\" =~ ^v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$ ]]; then\n            echo \"core-ref must be an exact SemVer Go module tag\" >&2\n            exit 1\n          fi",
			want: "input validation must run after checkout and before setup-go",
		},
		{
			name: "reusable input validation before checkout",
			jobs: workflowCoverageJobs("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - name: Validate inputs\n        run: echo INPUT_GO_VERSION INPUT_CORE_REF\n      - uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n      - uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false\n      - uses: extractions/setup-just@v4\n        with:\n          just-version: \"1.59.0\"\n      - env:\n          CORE_COVERGATE_REF: ${{ inputs.core-ref }}\n        run: just check\n      - uses: actions/upload-artifact@v7\n        with:\n          name: coverage-${{ matrix.goos }}-${{ matrix.goarch }}\n          path: |\n            coverage/inventory.json\n            coverage/report.json\n          if-no-files-found: error\n"),
			want: "input validation must run after checkout and before setup-go",
		},
	})
	workflowCoverageReject(t, ValidateSelfWorkflow, self, []workflowCoverageMutation{
		{
			name: "coverage steps out of order",
			old:  "      - name: Checkout\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: \"1.27.5\"\n          cache: false",
			new:  "      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: \"1.27.5\"\n          cache: false\n      - name: Checkout\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}",
			want: "coverage steps are out of order",
		},
	})
}

func TestCoverageJustfileRejections(t *testing.T) {
	justfile := readFixture(t, "justfile")
	workflowCoverageReject(t, ValidateJustfile, justfile, []workflowCoverageMutation{
		{
			name: "duplicate recipe",
			old:  "release-check: check audit",
			new:  "release-check: check audit\n\ncoverage:\n    echo duplicate",
			want: "duplicate just recipe",
		},
		{
			name: "missing coverage recipe",
			old:  "\ncoverage:\n",
			new:  "\ncoverage2:\n",
			want: "must define a coverage recipe",
		},
		{
			name: "missing check recipe",
			old:  "check: lint coverage",
			new:  "verify: lint coverage",
			want: "must define a check recipe",
		},
		{
			name: "module reference outside coverage recipe",
			old:  "# Local quality gates for the core module.",
			new:  "# go run github.com/outelier/core/cmd/covergate@v0.1.0",
			want: "must not depend on github.com/outelier/core/cmd/covergate",
		},
		{
			name: "non-portable recipe shell",
			old:  "lint:\n    go vet ./...",
			new:  "lint:\n    grep -r todo .\n    go vet ./...",
			want: "not windows-compatible",
		},
		{
			name: "shell command substitution",
			old:  "    go vet ./...",
			new:  "    go vet $(go env GOROOT)",
			want: "shell command substitution",
		},
	})
	workflowCoverageAccept(t, ValidateJustfile, justfile, workflowCoverageMutation{
		name: "check body invokes coverage",
		old:  "check: lint coverage",
		new:  "check: lint\n    just coverage",
	})
	workflowCoverageAccept(t, ValidateJustfile, justfile, workflowCoverageMutation{
		name: "top-level settings and orphan indentation",
		old:  "# Local quality gates for the core module.",
		new:  "set shell := [\"bash\", \"-c\"]\ntop-level without colon\n: empty name\n  orphan line",
	})
}

func TestCoverageMergeJobRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	mergeSteps := func(steps string) string {
		return "\n    if: ${{ !cancelled() }}\n    needs: [coverage]\n    steps:\n" + steps
	}
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "merge job not a mapping",
			text: workflowCoverageMergeJob(t, reusable, " text\n"),
			want: "coverage-merge job must be a mapping",
		},
		{
			name: "merge job continues on error",
			text: workflowCoverageMergeJob(t, reusable, "\n    continue-on-error: true\n"),
			want: "must not continue on error",
		},
		{
			name: "merge permissions not a mapping",
			text: workflowCoverageMergeJob(t, reusable, "\n    permissions: read\n"),
			want: "coverage-merge permissions must be a mapping",
		},
		{
			name: "merge if not a string",
			text: workflowCoverageMergeJob(t, reusable, "\n    if: [x]\n"),
			want: "coverage-merge if must be a string",
		},
		{
			name: "merge without needs",
			text: workflowCoverageMergeJob(t, reusable, "\n    if: ${{ !cancelled() }}\n"),
			want: "must declare needs",
		},
		{
			name: "merge needs not a sequence",
			text: workflowCoverageMergeJob(t, reusable, "\n    if: ${{ !cancelled() }}\n    needs: coverage\n"),
			want: "needs must be a sequence",
		},
		{
			name: "merge without steps",
			text: workflowCoverageMergeJob(t, reusable, "\n    if: ${{ !cancelled() }}\n    needs: [coverage]\n"),
			want: "must declare steps",
		},
		{
			name: "merge steps not a sequence",
			text: workflowCoverageMergeJob(t, reusable, "\n    if: ${{ !cancelled() }}\n    needs: [coverage]\n    steps: text\n"),
			want: "coverage-merge steps must be a sequence",
		},
		{
			name: "merge step not a mapping",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - 42\n")),
			want: "coverage-merge step 0 must be a mapping",
		},
		{
			name: "merge step continues on error",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - continue-on-error: true\n")),
			want: "must not continue on error",
		},
		{
			name: "merge step uses not a string",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: 42\n")),
			want: "coverage-merge step uses must be a string",
		},
		{
			name: "duplicate merge checkout",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n      - uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n")),
			want: "more than one checkout",
		},
		{
			name: "merge checkout mismatch",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.ref }}\n")),
			want: "coverage-merge checkout ref = \"${{ github.ref }}\", want ${{ github.sha }}",
		},
		{
			name: "duplicate merge download",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: actions/download-artifact@v8\n        with:\n          pattern: coverage-*\n          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false\n      - uses: actions/download-artifact@v8\n        with:\n          pattern: coverage-*\n          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false\n")),
			want: "more than one artifact download",
		},
		{
			name: "merge download pattern mismatch",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: actions/download-artifact@v8\n        with:\n          pattern: coverage\n          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false\n")),
			want: "download pattern = \"coverage\", want coverage-*",
		},
		{
			name: "merge unknown action uses a branch",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: example/action@main\n")),
			want: "moving branch",
		},
		{
			name: "merge step run not a string",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - run: [x]\n")),
			want: "coverage-merge step run must be a string",
		},
		{
			name: "merge step run interpolates inputs",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - run: \"echo ${{ inputs.core-ref }}\"\n")),
			want: "interpolates inputs or secrets",
		},
		{
			name: "merge step name not a string",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - name: 42\n")),
			want: "coverage-merge step name must be a string",
		},
		{
			name: "merge guard without run",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - name: Require successful coverage matrix\n")),
			want: "matrix guard must run a script",
		},
		{
			name: "merge guard misses reports env",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - name: Require successful coverage matrix\n        run: echo guard\n        env:\n          MATRIX_RESULT: ${{ needs.coverage.result }}\n")),
			want: "COVERAGE_REPORTS",
		},
		{
			name: "merge step without run",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - name: Verify six-platform coverage\n")),
			want: "coverage-merge step must run a script",
		},
		{
			name: "duplicate merge guard",
			old:  "      - name: Verify six-platform coverage\n        shell: bash",
			new:  "      - name: Require successful coverage matrix\n      - name: Verify six-platform coverage\n        shell: bash",
			want: "more than one matrix guard",
		},
		{
			name: "duplicate merge step",
			old:  "          go run github.com/outelier/core/cmd/covergate@\"${INPUT_CORE_REF}\" merge --reports \"$COVERAGE_REPORTS\"",
			new:  "          go run github.com/outelier/core/cmd/covergate@\"${INPUT_CORE_REF}\" merge --reports \"$COVERAGE_REPORTS\"\n      - name: Verify six-platform coverage",
			want: "more than one merge step",
		},
		{
			name: "merge step misses core ref env",
			old:  "        env:\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports\n          INPUT_CORE_REF: ${{ inputs.core-ref }}",
			new:  "        env:\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports\n          INPUT_CORE_REF: ${{ inputs.other }}",
			want: "INPUT_CORE_REF",
		},
		{
			name: "merge requires download step",
			old:  "      - name: Download coverage reports\n        uses: actions/download-artifact@v8\n        with:\n          pattern: coverage-*\n          path: ${{ runner.temp }}/coverage-reports\n          merge-multiple: false\n",
			new:  "",
			want: "coverage-merge requires checkout, setup-go, artifact download, matrix guard, and merge",
		},
		{
			name: "merge job missing checkout",
			text: workflowCoverageMergeJob(t, reusable, mergeSteps("      - uses: actions/download-artifact@v8\n        with:\n          pattern: coverage-*\n          path: ${{ runner.temp }}/coverage-reports\n")),
			want: "coverage-merge requires checkout, setup-go, artifact download, matrix guard, and merge",
		},
		{
			name: "merge checkout after setup-go",
			old:  "    runs-on: ubuntu-24.04\n    steps:\n      - name: Checkout consumer\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false\n",
			new:  "    runs-on: ubuntu-24.04\n    steps:\n      - name: Set up Go\n        uses: actions/setup-go@v7\n        with:\n          go-version: ${{ inputs.go-version }}\n          cache: false\n      - name: Checkout consumer\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n",
			want: "coverage-merge steps are out of order",
		},
	})
	workflowCoverageReject(t, ValidateSelfWorkflow, self, []workflowCoverageMutation{
		{
			name: "duplicate merge setup-go",
			text: workflowCoverageMergeJob(t, self, mergeSteps("      - uses: actions/setup-go@v7\n        with:\n          go-version: \"1.27.5\"\n          cache: false\n      - uses: actions/setup-go@v7\n        with:\n          go-version: \"1.27.5\"\n          cache: false\n")),
			want: "more than one setup-go",
		},
		{
			name: "merge setup-go version mismatch",
			text: workflowCoverageMergeJob(t, self, mergeSteps("      - uses: actions/setup-go@v7\n        with:\n          go-version: \"1.27.3\"\n          cache: false\n")),
			want: "setup-go go-version = \"1.27.3\", want \"1.27.5\"",
		},
		{
			name: "merge step misses reports env",
			old:  "        env:\n          COVERAGE_REPORTS: ${{ runner.temp }}/coverage-reports",
			new:  "        env:\n          OTHER: value",
			want: "COVERAGE_REPORTS",
		},
	})
}

func TestCoverageCoverageJobRejections(t *testing.T) {
	reusable := readFixture(t, filepath.Join(".github", "workflows", "reusable-go-ci.yml"))
	self := readFixture(t, filepath.Join(".github", "workflows", "ci.yml"))
	workflowCoverageCoverage := func(body string) string { return workflowCoverageJobs(body) }
	workflowCoverageReject(t, ValidateReusableWorkflow, reusable, []workflowCoverageMutation{
		{
			name: "coverage job not a mapping",
			jobs: "  coverage: text\n  coverage-merge: {}\n",
			want: "coverage job must be a mapping",
		},
		{
			name: "coverage job continues on error",
			jobs: "  coverage:\n    continue-on-error: true\n  coverage-merge: {}\n",
			want: "must not continue on error",
		},
		{
			name: "coverage job permissions not a mapping",
			jobs: "  coverage:\n    permissions: read\n  coverage-merge: {}\n",
			want: "coverage job permissions must be a mapping",
		},
		{
			name: "runs-on not a string",
			jobs: "  coverage:\n    runs-on: 42\n  coverage-merge: {}\n",
			want: "coverage job runs-on must be a string",
		},
		{
			name: "runs-on is not the matrix runner",
			jobs: "  coverage:\n    runs-on: ubuntu-24.04\n  coverage-merge: {}\n",
			want: "want ${{ matrix.runner }}",
		},
		{
			name: "strategy not a mapping",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n    strategy: text\n"),
			want: "coverage strategy must be a mapping",
		},
		{
			name: "fail-fast not a boolean",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n    strategy:\n      fail-fast: \"no\"\n"),
			want: "fail-fast must be a boolean",
		},
		{
			name: "fail-fast enabled",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n    strategy:\n      fail-fast: true\n"),
			want: "must disable fail-fast",
		},
		{
			name: "matrix not a mapping",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n    strategy:\n      fail-fast: false\n      matrix: text\n"),
			want: "coverage matrix must be a mapping",
		},
		{
			name: "include not a sequence",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n    strategy:\n      fail-fast: false\n      matrix:\n        include: text\n"),
			want: "matrix include must be a sequence",
		},
		{
			name: "matrix entry not a mapping",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "          - runner: ubuntu-24.04\n            goos: linux\n            goarch: amd64\n", "          - 42\n")),
			want: "matrix entry must be a mapping",
		},
		{
			name: "runner not a string",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "runner: ubuntu-24.04\n", "runner: [ubuntu-24.04]\n")),
			want: "matrix runner must be a string",
		},
		{
			name: "goos not a string",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "goos: linux\n", "goos: [linux]\n")),
			want: "matrix goos must be a string",
		},
		{
			name: "goarch not a string",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "goarch: amd64\n", "goarch: [amd64]\n")),
			want: "matrix goarch must be a string",
		},
		{
			name: "duplicate native runner",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "          - runner: ubuntu-24.04-arm\n            goos: linux\n            goarch: arm64\n", "          - runner: ubuntu-24.04\n            goos: linux\n            goarch: amd64\n")),
			want: "duplicate native runner",
		},
		{
			name: "missing steps",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix),
			want: "coverage job must declare steps",
		},
		{
			name: "steps not a sequence",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps: text\n"),
			want: "coverage job steps must be a sequence",
		},
		{
			name: "step not a mapping",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - 42\n"),
			want: "coverage step 0 must be a mapping",
		},
		{
			name: "step continues on error",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - continue-on-error: true\n"),
			want: "must not continue on error",
		},
		{
			name: "step uses not a string",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - uses: 42\n"),
			want: "coverage step uses must be a string",
		},
		{
			name: "run not a string",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - run: [x]\n"),
			want: "coverage step run must be a string",
		},
		{
			name: "run interpolates inputs",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - run: \"echo ${{ inputs.core-ref }}\"\n"),
			want: "interpolates inputs or secrets",
		},
		{
			name: "run builds core source",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - run: go run ./cmd/covergate collect --out coverage\n"),
			want: "must not build core source",
		},
		{
			name: "just check is not exact",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - run: just check --verbose\n"),
			want: "must be exactly \"just check\"",
		},
		{
			name: "just check without core ref env",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - name: Run quality gates\n        env:\n          OTHER: value\n        run: just check\n"),
			want: "CORE_COVERGATE_REF",
		},
		{
			name: "input validation step mask",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - name: Validate inputs\n        if: false\n        run: echo INPUT_GO_VERSION INPUT_CORE_REF\n"),
			want: "input validation must not declare if",
		},
		{
			name: "input validation misses core ref",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - name: Validate inputs\n        run: echo INPUT_GO_VERSION\n"),
			want: "must check both input values",
		},
		{
			name: "input validation misses go version",
			old:  `          if [[ ! "$INPUT_GO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then`,
			new:  `          if false; then`,
			want: "must check both input values",
		},
		{
			name: "missing coverage checkout",
			old:  "      - name: Checkout consumer\n        uses: actions/checkout@v7\n        with:\n          repository: ${{ github.repository }}\n          ref: ${{ github.sha }}\n",
			new:  "",
			want: "coverage job requires checkout, setup-go, setup-just, just check, and artifact upload",
		},
		{
			name: "matrix runner goos mismatch",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrixWith(t, "          - runner: ubuntu-24.04\n            goos: linux\n", "          - runner: ubuntu-24.04\n            goos: darwin\n")),
			want: "runner \"ubuntu-24.04\" maps to linux/amd64, got darwin/amd64",
		},
	})
	workflowCoverageReject(t, ValidateSelfWorkflow, self, []workflowCoverageMutation{
		{
			name: "duplicate just check",
			jobs: workflowCoverageCoverage("    runs-on: ${{ matrix.runner }}\n" + workflowCoverageMatrix + "    steps:\n      - run: just check\n      - run: just check\n"),
			want: "more than one just check",
		},
		{
			name: "setup-go cache omitted",
			old:  "          go-version: \"1.27.5\"\n          cache: false",
			new:  "          go-version: \"1.27.5\"",
			want: "setup-go must declare cache: false",
		},
	})
}

func workflowCoverageMatrixWith(t *testing.T, old, new string) string {
	t.Helper()
	if !strings.Contains(workflowCoverageMatrix, old) {
		t.Fatalf("matrix does not contain %q", old)
	}
	mutated := strings.Replace(workflowCoverageMatrix, old, new, 1)
	if mutated == workflowCoverageMatrix {
		t.Fatalf("matrix mutation %q did not apply", old)
	}
	return mutated
}

func workflowCoverageMergeJob(t *testing.T, fixture, tail string) string {
	t.Helper()
	marker := "\n  coverage-merge:"
	index := strings.Index(fixture, marker)
	if index < 0 {
		t.Fatalf("fixture has no coverage-merge job")
	}
	return fixture[:index] + marker + tail
}

func TestCoverageCallerContractRejections(t *testing.T) {
	caller := readFixture(t, filepath.Join("internal", "covergate", "testdata", "caller.yml"))
	jobPrefix := "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    uses: " + ReusableWorkflowUse + "\n"
	workflowCoverageReject(t, ValidateCaller, caller, []workflowCoverageMutation{
		{
			name: "invalid yaml",
			old:  "name: Consumer CI",
			new:  "name: [Consumer CI",
			want: "decode workflow yaml",
		},
		{
			name: "empty document",
			text: "# no workflow content\n",
			want: "workflow yaml is empty",
		},
		{
			name: "permissions not a mapping",
			old:  "permissions:\n  contents: read",
			new:  "permissions: read",
			want: "caller permissions must be a mapping",
		},
		{
			name: "missing permissions",
			old:  "permissions:\n  contents: read\n",
			new:  "",
			want: "must declare permissions: contents: read",
		},
		{
			name: "permissions without contents",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  actions: read",
			want: "must declare contents: read",
		},
		{
			name: "contents not a string",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  contents: [read]",
			want: "contents must be a string",
		},
		{
			name: "jobs not a mapping",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs: []\n",
			want: "caller jobs must be a mapping",
		},
		{
			name: "no jobs",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs: {}\n",
			want: "at least one job",
		},
		{
			name: "job not a mapping",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality: 42\n",
			want: "caller job quality must be a mapping",
		},
		{
			name: "steps not a sequence",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    steps: 42\n",
			want: "steps must be a sequence",
		},
		{
			name: "step not a mapping",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    steps:\n      - 42\n",
			want: "step 0 must be a mapping",
		},
		{
			name: "step uses not a string",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    steps:\n      - uses: 42\n",
			want: "caller step uses must be a string",
		},
		{
			name: "job uses not a string",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    uses: 42\n",
			want: "caller job uses must be a string",
		},
		{
			name: "unsupported job call",
			text: "name: Consumer CI\npermissions:\n  contents: read\njobs:\n  quality:\n    uses: other/workflows/ci.yml@v1\n",
			want: "only outelier/core/.github/workflows/reusable-go-ci.yml@v0 is supported",
		},
		{
			name: "top-level continue on error",
			old:  "permissions:\n  contents: read",
			new:  "permissions:\n  contents: read\ncontinue-on-error: true",
			want: "must not continue on error",
		},
		{
			name: "nested continue on error",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n  probe:\n    runs-on: ubuntu-24.04\n    continue-on-error: true\n",
			want: "must not continue on error",
		},
		{
			name: "continue on error in a sequence",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n  probe:\n    runs-on: ubuntu-24.04\n    steps:\n      - continue-on-error: true\n",
			want: "must not continue on error",
		},
		{
			name: "continue on error not a boolean",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n  probe:\n    runs-on: ubuntu-24.04\n    continue-on-error: \"yes\"\n",
			want: "continue-on-error must be a boolean",
		},
		{
			name: "secrets in a sequence",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n  probe:\n    - secrets: {}\n",
			want: "must not declare secrets",
		},
		{
			name: "secret interpolation",
			old:  "name: Consumer CI",
			new:  "name: ${{ secrets.TOKEN }}",
			want: "must not reference secrets",
		},
		{
			name: "with not a mapping",
			text: jobPrefix + "    with: text\n",
			want: "caller with must be a mapping",
		},
		{
			name: "missing go-version input",
			text: jobPrefix + "    with:\n      core-ref: v0.1.0\n      extra: value\n",
			want: "must include go-version",
		},
		{
			name: "inexact go-version",
			text: jobPrefix + "    with:\n      go-version: \"1.27\"\n      core-ref: v0.1.0\n",
			want: "not an exact go toolchain version",
		},
		{
			name: "missing core-ref input",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      extra: value\n",
			want: "must include core-ref",
		},
		{
			name: "core-ref not a string",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: [v0.1.0]\n",
			want: "core-ref must be a string",
		},
		{
			name: "core-ref non-hex forty characters",
			text: jobPrefix + "    with:\n      go-version: \"1.27.5\"\n      core-ref: " + strings.Repeat("z", 40) + "\n",
			want: "canonical exact semver",
		},
		{
			name: "call job declares steps",
			text: jobPrefix + "    steps:\n      - run: echo safe\n    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n",
			want: "must not declare steps",
		},
		{
			name: "call job declares runs-on",
			text: jobPrefix + "    runs-on: ubuntu-24.04\n    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n",
			want: "must not declare runs-on",
		},
		{
			name: "call job permissions not a mapping",
			text: jobPrefix + "    permissions: read\n    with:\n      go-version: \"1.27.5\"\n      core-ref: v0.1.0\n",
			want: "caller job quality permissions must be a mapping",
		},
	})
}
