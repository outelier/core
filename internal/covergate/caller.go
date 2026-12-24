package covergate

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// Consumer contracts. These constants are the single source of truth for the
// checked-in reusable workflow reference, its supported workflow major, and the
// exact tool and action pins asserted by the structural tests.
const (
	SelfWorkflowName       = "CI"
	ReusableWorkflowName   = "Reusable Go CI"
	CoverageJobID          = "coverage"
	CoverageMergeJobID     = "coverage-merge"
	RequiredGoVersion      = "1.27.5"
	SupportedWorkflowMajor = "v0"
	ReusableWorkflowPath   = "outelier/core/.github/workflows/reusable-go-ci.yml"
	ReusableWorkflowUse    = ReusableWorkflowPath + "@" + SupportedWorkflowMajor

	coverageReportsExpression = "${{ runner.temp }}/coverage-reports"
	coverageArtifactName      = "coverage-${{ matrix.goos }}-${{ matrix.goarch }}"
	coverageToolModule        = "github.com/outelier/core/cmd/covergate@"

	localCollectCommand  = "go run ./cmd/covergate collect --out coverage"
	localMergeCommand    = `go run ./cmd/covergate merge --reports "$COVERAGE_REPORTS"`
	pinnedMergeCommand   = `go run github.com/outelier/core/cmd/covergate@"${INPUT_CORE_REF}" merge --reports "$COVERAGE_REPORTS"`
	reusableRefEnv       = "CORE_COVERGATE_REF"
	pinnedJustVersion    = "1.59.0"
	validateInputsStepID = "Validate inputs"
	verifyGoStepID       = "Verify Go toolchain"
	matrixGuardStepID    = "Require successful coverage matrix"
	mergeStepID          = "Verify six-platform coverage"
	mergeCondition       = "${{ !cancelled() }}"
)

const (
	actionCheckout         = "actions/checkout@v7"
	actionSetupGo          = "actions/setup-go@v7"
	actionUploadArtifact   = "actions/upload-artifact@v7"
	actionDownloadArtifact = "actions/download-artifact@v8"
	actionSetupJust        = "extractions/setup-just@v4"
)

// pinnedActionVersions is the audited major-tag set. Each upstream major tag
// was confirmed to exist on 2026-12-03; Dependabot keeps the tags current.
var pinnedActionVersions = map[string]string{
	"actions/checkout":          "v7",
	"actions/setup-go":          "v7",
	"actions/upload-artifact":   "v7",
	"actions/download-artifact": "v8",
	"extractions/setup-just":    "v4",
}

// workflowTarget is one native runner label and the Go platform it measures.
type workflowTarget struct {
	Runner string
	GOOS   string
	GOARCH string
}

var workflowTargets = []workflowTarget{
	{Runner: "ubuntu-24.04", GOOS: "linux", GOARCH: "amd64"},
	{Runner: "ubuntu-24.04-arm", GOOS: "linux", GOARCH: "arm64"},
	{Runner: "macos-15-intel", GOOS: "darwin", GOARCH: "amd64"},
	{Runner: "macos-15", GOOS: "darwin", GOARCH: "arm64"},
	{Runner: "windows-2025", GOOS: "windows", GOARCH: "amd64"},
	{Runner: "windows-11-arm", GOOS: "windows", GOARCH: "arm64"},
}

var (
	exactGoVersionPattern     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	canonicalModuleTagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$`)
	versionRefPattern         = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+){0,2}$`)
	githubExpressionStart     = regexp.MustCompile(`\$\s*\{\s*\{`)
	secretsReferencePattern   = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])secrets([^A-Za-z0-9_]|$)`)
)

var inputValidationLines = []string{
	`set -euo pipefail`,
	`if [[ ! "$INPUT_GO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then`,
	`echo "go-version must be an exact Go toolchain version" >&2`,
	`exit 1`,
	`fi`,
	`if [[ ! "$INPUT_CORE_REF" =~ ` + canonicalModuleTagPattern.String() + ` ]]; then`,
	`echo "core-ref must be an exact SemVer Go module tag" >&2`,
	`exit 1`,
	`fi`,
}

var verifyGoLines = []string{
	`set -euo pipefail`,
	`got="$(go env GOVERSION)"`,
	`if [ "$got" != "$EXPECTED_GO_VERSION" ]; then`,
	`echo "effective Go version was $got, want $EXPECTED_GO_VERSION" >&2`,
	`exit 1`,
	`fi`,
}

var matrixGuardLines = []string{
	`set -euo pipefail`,
	`if [ "$MATRIX_RESULT" != "success" ]; then`,
	`echo "coverage matrix result was $MATRIX_RESULT" >&2`,
	`exit 1`,
	`fi`,
	`for platform in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64; do`,
	`test -f "$COVERAGE_REPORTS/coverage-$platform/inventory.json"`,
	`test -f "$COVERAGE_REPORTS/coverage-$platform/report.json"`,
	`done`,
}

func decodeWorkflowYAML(data []byte) (map[string]any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("covergate: decode workflow YAML: %w", err)
	}
	if doc == nil {
		return nil, errors.New("covergate: workflow YAML is empty")
	}
	return doc, nil
}

func mappingValue(value any, field string) (map[string]any, error) {
	mapping, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("covergate: %s must be a mapping, got %T", field, value)
	}
	return mapping, nil
}

func sequenceValue(value any, field string) ([]any, error) {
	sequence, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("covergate: %s must be a sequence, got %T", field, value)
	}
	return sequence, nil
}

func stringValue(value any, field string) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("covergate: %s must be a string, got %T", field, value)
	}
	return text, nil
}

func boolValue(value any, field string) (bool, error) {
	flag, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("covergate: %s must be a boolean, got %T", field, value)
	}
	return flag, nil
}

// ValidateCaller checks a consumer workflow that calls the reusable core CI at
// job level. Exactly one job may make the legal reusable call, under any job
// ID. Every job must be read-only and secret-free, and step-level workflow
// calls are rejected as disguised calls.
func ValidateCaller(data []byte) error {
	doc, err := decodeWorkflowYAML(data)
	if err != nil {
		return err
	}
	if err := rejectSecrets(doc, "caller"); err != nil {
		return err
	}
	if err := rejectContinueOnError(doc, "caller"); err != nil {
		return err
	}
	permissions, ok := doc["permissions"]
	if !ok {
		return errors.New("covergate: caller must declare permissions: contents: read")
	}
	if err := validateReadPermissions(permissions, "caller permissions"); err != nil {
		return err
	}
	jobs, err := mappingValue(doc["jobs"], "caller jobs")
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return errors.New("covergate: caller must declare at least one job")
	}

	callID := ""
	var callJob map[string]any
	calls := 0
	for jobID, rawJob := range jobs {
		job, err := mappingValue(rawJob, "caller job "+jobID)
		if err != nil {
			return err
		}
		if jobPermissions, ok := job["permissions"]; ok {
			if err := validateReadPermissions(jobPermissions, "caller job "+jobID+" permissions"); err != nil {
				return err
			}
		}
		if stepsValue, ok := job["steps"]; ok {
			steps, err := sequenceValue(stepsValue, "caller job "+jobID+" steps")
			if err != nil {
				return err
			}
			for index, rawStep := range steps {
				step, err := mappingValue(rawStep, fmt.Sprintf("caller job %s step %d", jobID, index))
				if err != nil {
					return err
				}
				use, hasUse, err := optionalString(step, "uses", "caller step uses")
				if err != nil {
					return err
				}
				if hasUse && isWorkflowReference(use) {
					return fmt.Errorf(
						"covergate: caller job %s declares a disguised step-level workflow call %q; call %s at job level",
						jobID, use, ReusableWorkflowUse,
					)
				}
			}
		}
		useValue, ok := job["uses"]
		if !ok {
			continue
		}
		use, err := stringValue(useValue, "caller job uses")
		if err != nil {
			return err
		}
		if use != ReusableWorkflowUse {
			if strings.HasPrefix(use, ReusableWorkflowPath+"@") {
				return fmt.Errorf("covergate: caller job %s uses %q; use the supported workflow major %q", jobID, use, ReusableWorkflowUse)
			}
			return fmt.Errorf(
				"covergate: caller job %s uses %q; only %s is supported",
				jobID, use, ReusableWorkflowUse,
			)
		}
		calls++
		if calls > 1 {
			return fmt.Errorf("covergate: caller must declare exactly one legal job-level reusable workflow call, found duplicate in %s", jobID)
		}
		callID = jobID
		callJob = job
	}
	if calls != 1 {
		return fmt.Errorf("covergate: caller must declare exactly one legal job-level reusable workflow call, found %d", calls)
	}
	for _, forbidden := range []string{"steps", "runs-on"} {
		if _, ok := callJob[forbidden]; ok {
			return fmt.Errorf(
				"covergate: caller job %s must not declare %s; call %s at job level",
				callID, forbidden, ReusableWorkflowUse,
			)
		}
	}
	return validateCallerInputs(callJob)
}

func isWorkflowReference(use string) bool {
	return strings.Contains(use, "/.github/workflows/") || strings.HasPrefix(use, ".github/workflows/")
}

func validateCallerInputs(job map[string]any) error {
	inputs, err := mappingValue(job["with"], "caller with")
	if err != nil {
		return err
	}
	if len(inputs) != 2 {
		return fmt.Errorf("covergate: caller inputs must be exactly go-version and core-ref, got %v", sortedKeys(inputs))
	}
	goVersionValue, ok := inputs["go-version"]
	if !ok {
		return errors.New("covergate: caller inputs must include go-version")
	}
	goVersion, err := stringValue(goVersionValue, "caller go-version")
	if err != nil {
		return err
	}
	if !exactGoVersionPattern.MatchString(goVersion) {
		return fmt.Errorf("covergate: caller go-version %q is not an exact Go toolchain version", goVersion)
	}
	coreRefValue, ok := inputs["core-ref"]
	if !ok {
		return errors.New("covergate: caller inputs must include core-ref")
	}
	coreRef, err := stringValue(coreRefValue, "caller core-ref")
	if err != nil {
		return err
	}
	return validateModuleTag(coreRef)
}

func validateModuleTag(tag string) error {
	if tag == SupportedWorkflowMajor {
		return fmt.Errorf("covergate: core-ref %q is a workflow major alias, not an exact module tag", tag)
	}
	if len(tag) == 40 && isHex(tag) {
		return fmt.Errorf("covergate: core-ref %q is a commit SHA, not an exact module tag", tag)
	}
	if !canonicalModuleTagPattern.MatchString(tag) {
		return fmt.Errorf("covergate: core-ref %q is not a canonical exact SemVer Go module tag", tag)
	}
	return nil
}

func isHex(value string) bool {
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return false
		}
	}
	return true
}

// ValidateReusableWorkflow checks the core-owned workflow_call contract. It
// requires exactly the two string inputs, no secrets, contents: read, the six
// native matrix, a consumer checkout at the triggering SHA, mandatory
// coverage, and the pinned merge command.
func ValidateReusableWorkflow(data []byte) error {
	doc, err := decodeWorkflowYAML(data)
	if err != nil {
		return err
	}
	return validateWorkflow(doc, true)
}

// ValidateSelfWorkflow checks core's own ci.yml against the same six-target
// coverage contract, using the checked-in covergate command for the merge.
func ValidateSelfWorkflow(data []byte) error {
	doc, err := decodeWorkflowYAML(data)
	if err != nil {
		return err
	}
	return validateWorkflow(doc, false)
}

func validateWorkflow(doc map[string]any, reusable bool) error {
	expectedName := SelfWorkflowName
	if reusable {
		expectedName = ReusableWorkflowName
	}
	name, err := stringValue(doc["name"], "workflow name")
	if err != nil {
		return err
	}
	if name != expectedName {
		return fmt.Errorf("covergate: workflow name = %q, want %q", name, expectedName)
	}
	if err := rejectSecrets(doc, "workflow"); err != nil {
		return err
	}
	if err := rejectContinueOnError(doc, "workflow"); err != nil {
		return err
	}
	if err := validateTriggers(doc, reusable); err != nil {
		return err
	}
	permissions, ok := doc["permissions"]
	if !ok {
		return errors.New("covergate: workflow must declare permissions: contents: read")
	}
	if err := validateReadPermissions(permissions, "workflow permissions"); err != nil {
		return err
	}

	jobs, err := mappingValue(doc["jobs"], "workflow jobs")
	if err != nil {
		return err
	}
	if _, ok := jobs[CoverageJobID]; !ok {
		return fmt.Errorf("covergate: workflow is missing the %s job", CoverageJobID)
	}
	mergeValue, ok := jobs[CoverageMergeJobID]
	if !ok {
		return fmt.Errorf("covergate: workflow is missing the %s job", CoverageMergeJobID)
	}
	if len(jobs) != 2 {
		return fmt.Errorf("covergate: workflow must declare exactly the coverage and coverage-merge jobs, got %v", sortedKeys(jobs))
	}
	if err := validateCoverageJob(doc, jobs, reusable); err != nil {
		return err
	}
	return validateMergeJob(doc, mergeValue, reusable)
}

func validateTriggers(doc map[string]any, reusable bool) error {
	onValue, ok := doc["on"]
	if !ok {
		return errors.New("covergate: workflow must declare an on trigger")
	}
	triggers, err := mappingValue(onValue, "workflow on")
	if err != nil {
		return err
	}
	if reusable {
		if len(triggers) != 1 {
			return fmt.Errorf("covergate: reusable workflow must be workflow_call only, got %v", sortedKeys(triggers))
		}
		callValue, ok := triggers["workflow_call"]
		if !ok {
			return errors.New("covergate: reusable workflow must declare workflow_call")
		}
		return validateWorkflowCall(callValue)
	}
	for _, required := range []string{"pull_request", "push", "workflow_dispatch"} {
		if _, ok := triggers[required]; !ok {
			return fmt.Errorf("covergate: self workflow must run on %s", required)
		}
	}
	if len(triggers) != 3 {
		return fmt.Errorf("covergate: self workflow has unexpected triggers %v", sortedKeys(triggers))
	}
	return nil
}

func validateWorkflowCall(value any) error {
	call, err := mappingValue(value, "workflow_call")
	if err != nil {
		return err
	}
	if _, ok := call["secrets"]; ok {
		return errors.New("covergate: reusable workflow must not declare secrets")
	}
	inputsValue, ok := call["inputs"]
	if !ok {
		return errors.New("covergate: reusable workflow must declare workflow_call inputs")
	}
	inputs, err := mappingValue(inputsValue, "workflow_call inputs")
	if err != nil {
		return err
	}
	if len(inputs) != 2 {
		return fmt.Errorf("covergate: workflow_call inputs must be exactly go-version and core-ref, got %v", sortedKeys(inputs))
	}
	for _, name := range []string{"go-version", "core-ref"} {
		rawInput, ok := inputs[name]
		if !ok {
			return fmt.Errorf("covergate: workflow_call input %s is missing", name)
		}
		input, err := mappingValue(rawInput, "workflow_call input "+name)
		if err != nil {
			return err
		}
		required, err := boolValue(input["required"], "workflow_call input "+name+" required")
		if err != nil {
			return err
		}
		if !required {
			return fmt.Errorf("covergate: workflow_call input %s must be required", name)
		}
		kind, err := stringValue(input["type"], "workflow_call input "+name+" type")
		if err != nil {
			return err
		}
		if kind != "string" {
			return fmt.Errorf("covergate: workflow_call input %s type = %q, want string", name, kind)
		}
		if _, ok := input["default"]; ok {
			return fmt.Errorf("covergate: workflow_call input %s must not declare a default", name)
		}
		description, err := stringValue(input["description"], "workflow_call input "+name+" description")
		if err != nil {
			return err
		}
		if strings.TrimSpace(description) == "" {
			return fmt.Errorf("covergate: workflow_call input %s must have a description", name)
		}
	}
	return nil
}

func validateCoverageJob(doc, jobs map[string]any, reusable bool) error {
	job, err := mappingValue(jobs[CoverageJobID], "coverage job")
	if err != nil {
		return err
	}
	if err := rejectContinueOnError(job, "coverage job"); err != nil {
		return err
	}
	if jobPermissions, ok := job["permissions"]; ok {
		if err := validateReadPermissions(jobPermissions, "coverage job permissions"); err != nil {
			return err
		}
	}
	runsOn, err := stringValue(job["runs-on"], "coverage job runs-on")
	if err != nil {
		return err
	}
	if runsOn != "${{ matrix.runner }}" {
		return fmt.Errorf("covergate: coverage job runs-on = %q, want ${{ matrix.runner }}", runsOn)
	}
	if err := validateMatrix(job); err != nil {
		return err
	}
	stepsValue, ok := job["steps"]
	if !ok {
		return errors.New("covergate: coverage job must declare steps")
	}
	steps, err := sequenceValue(stepsValue, "coverage job steps")
	if err != nil {
		return err
	}

	checkoutIndex, setupGoIndex, setupJustIndex, validateIndex, verifyGoIndex, checkIndex, uploadIndex := -1, -1, -1, -1, -1, -1, -1
	for index, rawStep := range steps {
		step, err := mappingValue(rawStep, fmt.Sprintf("coverage step %d", index))
		if err != nil {
			return err
		}
		use, hasUse, err := optionalString(step, "uses", "coverage step uses")
		if err != nil {
			return err
		}
		if hasUse {
			switch use {
			case actionCheckout:
				if checkoutIndex >= 0 {
					return errors.New("covergate: coverage job has more than one checkout")
				}
				checkoutIndex = index
				if err := validateCheckoutStep(step, "coverage checkout"); err != nil {
					return err
				}
			case actionSetupGo:
				if setupGoIndex >= 0 {
					return errors.New("covergate: coverage job has more than one setup-go")
				}
				setupGoIndex = index
				if err := validateSetupGoStep(step, reusable); err != nil {
					return err
				}
			case actionSetupJust:
				if setupJustIndex >= 0 {
					return errors.New("covergate: coverage job has more than one setup-just")
				}
				setupJustIndex = index
				if err := validateSetupJustStep(step); err != nil {
					return err
				}
			case actionUploadArtifact:
				if uploadIndex >= 0 {
					return errors.New("covergate: coverage job has more than one artifact upload")
				}
				uploadIndex = index
				if err := validateUploadStep(step); err != nil {
					return err
				}
			default:
				if err := validatePinnedAction(use, "coverage step"); err != nil {
					return err
				}
			}
		}
		run, hasRun, err := optionalString(step, "run", "coverage step run")
		if err != nil {
			return err
		}
		if hasRun {
			if githubExpressionStart.MatchString(run) {
				return errors.New("covergate: coverage step interpolates inputs or secrets into a shell; GitHub expressions are not allowed in run scripts")
			}
			if err := rejectCoreSourceWork(run, reusable); err != nil {
				return err
			}
			if strings.Contains(run, "just check") {
				if strings.TrimSpace(run) != "just check" {
					return fmt.Errorf("covergate: coverage command must be exactly %q, got %q", "just check", run)
				}
				if err := rejectStepMask(step, "quality gate"); err != nil {
					return err
				}
				if checkIndex >= 0 {
					return errors.New("covergate: coverage job has more than one just check step")
				}
				checkIndex = index
				if reusable {
					if err := requireStepEnv(step, reusableRefEnv, "${{ inputs.core-ref }}"); err != nil {
						return err
					}
				}
				if err := requireStepEnv(step, "GOTOOLCHAIN", "local"); err != nil {
					return err
				}
			}
		}
		name, _ := step["name"].(string)
		switch name {
		case validateInputsStepID:
			if validateIndex >= 0 {
				return errors.New("covergate: coverage job has more than one input validation step")
			}
			validateIndex = index
			if !hasRun {
				return errors.New("covergate: input validation must run a script")
			}
			if err := validateInputStep(step, run); err != nil {
				return err
			}
		case verifyGoStepID:
			if verifyGoIndex >= 0 {
				return errors.New("covergate: coverage job has more than one Go toolchain verification step")
			}
			verifyGoIndex = index
			if !hasRun {
				return errors.New("covergate: Go toolchain verification must run a script")
			}
			if err := validateVerifyGoStep(step, run, reusable); err != nil {
				return err
			}
		}
	}
	if checkoutIndex < 0 || setupGoIndex < 0 || setupJustIndex < 0 || checkIndex < 0 || uploadIndex < 0 {
		return errors.New("covergate: coverage job requires checkout, setup-go, setup-just, just check, and artifact upload")
	}
	if verifyGoIndex < 0 {
		return errors.New("covergate: coverage job must verify effective Go toolchain")
	}
	if checkoutIndex > setupGoIndex || setupGoIndex > verifyGoIndex || verifyGoIndex > setupJustIndex || setupJustIndex > checkIndex || checkIndex > uploadIndex {
		return errors.New("covergate: coverage steps are out of order")
	}
	if reusable {
		if validateIndex < 0 {
			return errors.New("covergate: reusable coverage job must validate inputs before use")
		}
		if validateIndex < checkoutIndex || validateIndex > setupGoIndex {
			return errors.New("covergate: input validation must run after checkout and before setup-go")
		}
	}
	return nil
}

func validateMatrix(job map[string]any) error {
	strategy, err := mappingValue(job["strategy"], "coverage strategy")
	if err != nil {
		return err
	}
	failFast, err := boolValue(strategy["fail-fast"], "coverage fail-fast")
	if err != nil {
		return err
	}
	if failFast {
		return errors.New("covergate: coverage matrix must disable fail-fast")
	}
	matrix, err := mappingValue(strategy["matrix"], "coverage matrix")
	if err != nil {
		return err
	}
	include, err := sequenceValue(matrix["include"], "coverage matrix include")
	if err != nil {
		return err
	}
	if len(include) != len(workflowTargets) {
		return fmt.Errorf("covergate: coverage matrix has %d targets, want %d", len(include), len(workflowTargets))
	}
	seen := make(map[string]workflowTarget, len(include))
	for _, raw := range include {
		entry, err := mappingValue(raw, "coverage matrix entry")
		if err != nil {
			return err
		}
		runner, err := stringValue(entry["runner"], "coverage matrix runner")
		if err != nil {
			return err
		}
		goos, err := stringValue(entry["goos"], "coverage matrix goos")
		if err != nil {
			return err
		}
		goarch, err := stringValue(entry["goarch"], "coverage matrix goarch")
		if err != nil {
			return err
		}
		target, ok := expectedTarget(runner)
		if !ok {
			return fmt.Errorf("covergate: unknown native runner %q", runner)
		}
		if target.GOOS != goos || target.GOARCH != goarch {
			return fmt.Errorf("covergate: runner %q maps to %s/%s, got %s/%s", runner, target.GOOS, target.GOARCH, goos, goarch)
		}
		if _, duplicate := seen[runner]; duplicate {
			return fmt.Errorf("covergate: duplicate native runner %q", runner)
		}
		seen[runner] = target
	}
	return nil
}

func expectedTarget(runner string) (workflowTarget, bool) {
	for _, target := range workflowTargets {
		if target.Runner == runner {
			return target, true
		}
	}
	return workflowTarget{}, false
}

func validateCheckoutStep(step map[string]any, field string) error {
	use, err := stringValue(step["uses"], field+" uses")
	if err != nil {
		return err
	}
	if use != actionCheckout {
		return fmt.Errorf("covergate: %s must use %s, got %s", field, actionCheckout, use)
	}
	with, err := mappingValue(step["with"], field+" with")
	if err != nil {
		return err
	}
	repository, err := stringValue(with["repository"], field+" repository")
	if err != nil {
		return err
	}
	if repository != "${{ github.repository }}" {
		return fmt.Errorf("covergate: %s repository = %q, want ${{ github.repository }}", field, repository)
	}
	ref, err := stringValue(with["ref"], field+" ref")
	if err != nil {
		return err
	}
	if ref != "${{ github.sha }}" {
		return fmt.Errorf("covergate: %s ref = %q, want ${{ github.sha }}", field, ref)
	}
	if _, ok := with["path"]; ok {
		return fmt.Errorf("covergate: %s must not set path", field)
	}
	return nil
}

func validateSetupGoStep(step map[string]any, reusable bool) error {
	with, err := mappingValue(step["with"], "setup-go with")
	if err != nil {
		return err
	}
	versionValue, ok := with["go-version"]
	if !ok {
		return errors.New("covergate: setup-go must declare go-version")
	}
	version, err := stringValue(versionValue, "setup-go go-version")
	if err != nil {
		return err
	}
	want := RequiredGoVersion
	if reusable {
		want = "${{ inputs.go-version }}"
	}
	if version != want {
		return fmt.Errorf("covergate: setup-go go-version = %q, want %q", version, want)
	}
	cacheValue, ok := with["cache"]
	if !ok {
		return errors.New("covergate: setup-go must declare cache: false")
	}
	cache, err := boolValue(cacheValue, "setup-go cache")
	if err != nil {
		return err
	}
	if cache {
		return errors.New("covergate: setup-go must disable module caching for reproducible coverage")
	}
	return nil
}

func validateSetupJustStep(step map[string]any) error {
	with, err := mappingValue(step["with"], "setup-just with")
	if err != nil {
		return err
	}
	version, err := stringValue(with["just-version"], "setup-just just-version")
	if err != nil {
		return err
	}
	if version != pinnedJustVersion {
		return fmt.Errorf("covergate: just-version = %q, want %q", version, pinnedJustVersion)
	}
	return nil
}

func validateUploadStep(step map[string]any) error {
	if condition, ok := step["if"]; ok {
		text, err := stringValue(condition, "upload if")
		if err != nil {
			return err
		}
		if strings.TrimSpace(text) != "success()" && strings.TrimSpace(text) != "${{ success() }}" {
			return fmt.Errorf("covergate: coverage upload must run only on success, got if: %s", text)
		}
	}
	with, err := mappingValue(step["with"], "upload with")
	if err != nil {
		return err
	}
	name, err := stringValue(with["name"], "upload name")
	if err != nil {
		return err
	}
	if name != coverageArtifactName {
		return fmt.Errorf("covergate: upload name = %q, want %q", name, coverageArtifactName)
	}
	path, err := stringValue(with["path"], "upload path")
	if err != nil {
		return err
	}
	lines := nonEmptyLines(path)
	sort.Strings(lines)
	if strings.Join(lines, "\n") != "coverage/inventory.json\ncoverage/report.json" {
		return fmt.Errorf("covergate: upload path = %q, want exactly coverage/inventory.json and coverage/report.json", path)
	}
	ifFiles, err := stringValue(with["if-no-files-found"], "upload if-no-files-found")
	if err != nil {
		return err
	}
	if ifFiles != "error" {
		return fmt.Errorf("covergate: upload if-no-files-found = %q, want error", ifFiles)
	}
	return nil
}

func validateMergeJob(doc, mergeValue any, reusable bool) error {
	merge, err := mappingValue(mergeValue, "coverage-merge job")
	if err != nil {
		return err
	}
	if err := rejectContinueOnError(merge, "coverage-merge job"); err != nil {
		return err
	}
	if permissions, ok := merge["permissions"]; ok {
		if err := validateReadPermissions(permissions, "coverage-merge permissions"); err != nil {
			return err
		}
	}
	condition, ok := merge["if"]
	if !ok {
		return fmt.Errorf("covergate: coverage-merge must declare if: %s", mergeCondition)
	}
	conditionText, err := stringValue(condition, "coverage-merge if")
	if err != nil {
		return err
	}
	if strings.TrimSpace(conditionText) != mergeCondition {
		return fmt.Errorf("covergate: coverage-merge if = %q, want %q", conditionText, mergeCondition)
	}
	needsValue, ok := merge["needs"]
	if !ok {
		return errors.New("covergate: coverage-merge must declare needs")
	}
	needs, err := sequenceValue(needsValue, "coverage-merge needs")
	if err != nil {
		return err
	}
	if len(needs) != 1 || needs[0] != CoverageJobID {
		return fmt.Errorf("covergate: coverage-merge needs = %v, want [%s]", needs, CoverageJobID)
	}
	stepsValue, ok := merge["steps"]
	if !ok {
		return errors.New("covergate: coverage-merge must declare steps")
	}
	steps, err := sequenceValue(stepsValue, "coverage-merge steps")
	if err != nil {
		return err
	}
	checkoutIndex, setupGoIndex, downloadIndex, guardIndex, mergeIndex, validateIndex, verifyGoIndex := -1, -1, -1, -1, -1, -1, -1
	for index, rawStep := range steps {
		step, err := mappingValue(rawStep, fmt.Sprintf("coverage-merge step %d", index))
		if err != nil {
			return err
		}
		use, hasUse, err := optionalString(step, "uses", "coverage-merge step uses")
		if err != nil {
			return err
		}
		if hasUse {
			switch use {
			case actionCheckout:
				if checkoutIndex >= 0 {
					return errors.New("covergate: coverage-merge has more than one checkout")
				}
				checkoutIndex = index
				if err := validateCheckoutStep(step, "coverage-merge checkout"); err != nil {
					return err
				}
			case actionSetupGo:
				if setupGoIndex >= 0 {
					return errors.New("covergate: coverage-merge has more than one setup-go")
				}
				setupGoIndex = index
				if err := validateSetupGoStep(step, reusable); err != nil {
					return err
				}
			case actionDownloadArtifact:
				if downloadIndex >= 0 {
					return errors.New("covergate: coverage-merge has more than one artifact download")
				}
				downloadIndex = index
				if err := validateDownloadStep(step); err != nil {
					return err
				}
			default:
				if err := validatePinnedAction(use, "coverage-merge step"); err != nil {
					return err
				}
			}
		}
		run, hasRun, err := optionalString(step, "run", "coverage-merge step run")
		if err != nil {
			return err
		}
		if hasRun {
			if githubExpressionStart.MatchString(run) {
				return errors.New("covergate: coverage-merge interpolates inputs or secrets into a shell; GitHub expressions are not allowed in run scripts")
			}
			if err := rejectCoreSourceWork(run, reusable); err != nil {
				return err
			}
		}
		name, hasName, err := optionalString(step, "name", "coverage-merge step name")
		if err != nil {
			return err
		}
		if !hasName {
			continue
		}
		switch name {
		case validateInputsStepID:
			if validateIndex >= 0 {
				return errors.New("covergate: coverage-merge has more than one input validation step")
			}
			validateIndex = index
			if !hasRun {
				return errors.New("covergate: input validation must run a script")
			}
			if err := validateInputStep(step, run); err != nil {
				return err
			}
		case verifyGoStepID:
			if verifyGoIndex >= 0 {
				return errors.New("covergate: coverage-merge has more than one Go toolchain verification step")
			}
			verifyGoIndex = index
			if !hasRun {
				return errors.New("covergate: Go toolchain verification must run a script")
			}
			if err := validateVerifyGoStep(step, run, reusable); err != nil {
				return err
			}
		case matrixGuardStepID:
			if guardIndex >= 0 {
				return errors.New("covergate: coverage-merge has more than one matrix guard")
			}
			guardIndex = index
			if err := rejectStepMask(step, "matrix guard"); err != nil {
				return err
			}
			if !hasRun {
				return errors.New("covergate: matrix guard must run a script")
			}
			if err := requireStepEnv(step, "MATRIX_RESULT", "${{ needs.coverage.result }}"); err != nil {
				return err
			}
			if err := requireStepEnv(step, "COVERAGE_REPORTS", coverageReportsExpression); err != nil {
				return err
			}
			if err := validateExactScript(run, matrixGuardLines, "matrix guard"); err != nil {
				return err
			}
		case mergeStepID:
			if mergeIndex >= 0 {
				return errors.New("covergate: coverage-merge has more than one merge step")
			}
			mergeIndex = index
			if err := rejectStepMask(step, "coverage-merge"); err != nil {
				return err
			}
			if !hasRun {
				return errors.New("covergate: coverage-merge step must run a script")
			}
			if err := requireStepEnv(step, "COVERAGE_REPORTS", coverageReportsExpression); err != nil {
				return err
			}
			if reusable {
				if err := requireStepEnv(step, "INPUT_CORE_REF", "${{ inputs.core-ref }}"); err != nil {
					return err
				}
			}
			if err := requireStepEnv(step, "GOTOOLCHAIN", "local"); err != nil {
				return err
			}
			if err := validateMergeCommand(run, reusable); err != nil {
				return err
			}
		}
	}
	if checkoutIndex < 0 || setupGoIndex < 0 || downloadIndex < 0 || guardIndex < 0 || mergeIndex < 0 {
		return errors.New("covergate: coverage-merge requires checkout, setup-go, artifact download, matrix guard, and merge")
	}
	if verifyGoIndex < 0 {
		return errors.New("covergate: coverage-merge must verify effective Go toolchain")
	}
	if checkoutIndex > setupGoIndex || setupGoIndex > verifyGoIndex || verifyGoIndex > downloadIndex || downloadIndex > guardIndex || guardIndex > mergeIndex {
		return errors.New("covergate: coverage-merge steps are out of order")
	}
	if reusable {
		if validateIndex < 0 {
			return errors.New("covergate: coverage-merge must validate inputs before use")
		}
		if validateIndex < checkoutIndex || validateIndex > setupGoIndex {
			return errors.New("covergate: coverage-merge input validation must run after checkout and before setup-go")
		}
	}
	return nil
}

func validateDownloadStep(step map[string]any) error {
	with, err := mappingValue(step["with"], "download with")
	if err != nil {
		return err
	}
	pattern, err := stringValue(with["pattern"], "download pattern")
	if err != nil {
		return err
	}
	if pattern != "coverage-*" {
		return fmt.Errorf("covergate: download pattern = %q, want coverage-*", pattern)
	}
	path, err := stringValue(with["path"], "download path")
	if err != nil {
		return err
	}
	if path != coverageReportsExpression {
		return fmt.Errorf("covergate: download path = %q, want %q outside the checkout", path, coverageReportsExpression)
	}
	if merged, ok := with["merge-multiple"]; ok {
		flag, err := boolValue(merged, "download merge-multiple")
		if err != nil {
			return err
		}
		if flag {
			return errors.New("covergate: download must preserve the six platform directories")
		}
	}
	return nil
}

func validateMergeCommand(run string, reusable bool) error {
	want := localMergeCommand
	if reusable {
		want = pinnedMergeCommand
	}
	return validateExactCommand(run, want, "coverage-merge")
}

func validateInputStep(step map[string]any, run string) error {
	if err := rejectStepMask(step, "input validation"); err != nil {
		return err
	}
	if !strings.Contains(run, "INPUT_GO_VERSION") || !strings.Contains(run, "INPUT_CORE_REF") {
		return errors.New("covergate: input validation must check both input values")
	}
	if err := requireStepEnv(step, "INPUT_GO_VERSION", "${{ inputs.go-version }}"); err != nil {
		return err
	}
	if err := requireStepEnv(step, "INPUT_CORE_REF", "${{ inputs.core-ref }}"); err != nil {
		return err
	}
	if err := requireBashShell(step, "input validation"); err != nil {
		return err
	}
	return validateExactScript(run, inputValidationLines, "input validation")
}

func validateVerifyGoStep(step map[string]any, run string, reusable bool) error {
	if err := rejectStepMask(step, "Go toolchain verification"); err != nil {
		return err
	}
	expected := "go" + RequiredGoVersion
	if reusable {
		expected = "go${{ inputs.go-version }}"
	}
	if err := requireStepEnv(step, "GOTOOLCHAIN", "local"); err != nil {
		return err
	}
	if err := requireStepEnv(step, "EXPECTED_GO_VERSION", expected); err != nil {
		return err
	}
	if err := requireBashShell(step, "Go toolchain verification"); err != nil {
		return err
	}
	return validateExactScript(run, verifyGoLines, "Go toolchain verification")
}

func requireBashShell(step map[string]any, field string) error {
	raw, ok := step["shell"]
	if !ok {
		return fmt.Errorf("covergate: %s must declare shell: bash", field)
	}
	shell, err := stringValue(raw, field+" shell")
	if err != nil {
		return err
	}
	if shell != "bash" {
		return fmt.Errorf("covergate: %s shell = %q, want bash", field, shell)
	}
	return nil
}

func rejectStepMask(step map[string]any, field string) error {
	for _, key := range []string{"if", "continue-on-error", "uses"} {
		if _, ok := step[key]; ok {
			return fmt.Errorf("covergate: %s must not declare %s", field, key)
		}
	}
	return nil
}

func normalizedCommandLines(script string) []string {
	script = strings.ReplaceAll(script, "\r\n", "\n")
	script = strings.ReplaceAll(script, "\r", "\n")
	lines := make([]string, 0)
	for _, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func validateExactCommand(script, want, field string) error {
	lines := normalizedCommandLines(script)
	matches := 0
	for _, line := range lines {
		if approvedSurroundingCommand(line) {
			continue
		}
		if line == want {
			matches++
			continue
		}
		return fmt.Errorf("covergate: %s contains unexpected command %q", field, line)
	}
	if matches != 1 {
		return fmt.Errorf("covergate: %s must contain exactly %q, found %d", field, want, matches)
	}
	return nil
}

// approvedSurroundingCommand permits only a fail-fast shell option or a simple
// test check. It deliberately rejects shell operators and substitutions so a
// surrounding line cannot mask or replace the exact gate command.
func approvedSurroundingCommand(line string) bool {
	switch line {
	case "set -euo pipefail", "set -eu", "set -e":
		return true
	}
	if !strings.HasPrefix(line, "test ") && !strings.HasPrefix(line, "[ ") {
		return false
	}
	if strings.ContainsAny(line, "|&;`\\") {
		return false
	}
	for _, forbidden := range []string{"$(", "<(", ">("} {
		if strings.Contains(line, forbidden) {
			return false
		}
	}
	return true
}

func validateExactScript(script string, want []string, field string) error {
	got := normalizedCommandLines(script)
	if !slices.Equal(got, want) {
		return fmt.Errorf("covergate: %s script = %v, want %v", field, got, want)
	}
	return nil
}

func rejectCoreSourceWork(run string, reusable bool) error {
	if !reusable {
		return nil
	}
	lower := strings.ToLower(run)
	if strings.Contains(lower, "git clone") && strings.Contains(lower, "outelier/core") {
		return errors.New("covergate: reusable workflow must not clone core source")
	}
	for _, fragment := range []string{
		"go build github.com/outelier/core",
		"go test github.com/outelier/core",
		"go run ./cmd/covergate",
	} {
		if strings.Contains(lower, fragment) {
			return fmt.Errorf("covergate: reusable workflow must not build core source (%s)", fragment)
		}
	}
	return nil
}

func validateActionRef(use, field string) error {
	repo, ref, ok := strings.Cut(use, "@")
	if !ok || repo == "" || ref == "" {
		return fmt.Errorf("covergate: %s %q is not pinned to a version", field, use)
	}
	switch ref {
	case "main", "master", "HEAD":
		return fmt.Errorf("covergate: %s %q uses a moving branch", field, use)
	}
	if !versionRefPattern.MatchString(ref) {
		return fmt.Errorf("covergate: %s %q must use a stable version tag", field, use)
	}
	return nil
}

func validatePinnedAction(use, field string) error {
	repo, ref, ok := strings.Cut(use, "@")
	if !ok {
		return validateActionRef(use, field)
	}
	if want, known := pinnedActionVersions[repo]; known {
		if ref != want {
			return fmt.Errorf("covergate: %s uses %s@%s, want @%s", field, repo, ref, want)
		}
		return nil
	}
	return validateActionRef(use, field)
}

func validateReadPermissions(value any, field string) error {
	permissions, err := mappingValue(value, field)
	if err != nil {
		return err
	}
	if len(permissions) != 1 {
		return fmt.Errorf("covergate: %s must be exactly contents: read, got %v", field, sortedKeys(permissions))
	}
	contents, ok := permissions["contents"]
	if !ok {
		return fmt.Errorf("covergate: %s must declare contents: read", field)
	}
	mode, err := stringValue(contents, field+" contents")
	if err != nil {
		return err
	}
	if mode != "read" {
		return fmt.Errorf("covergate: %s contents = %q, want read", field, mode)
	}
	return nil
}

func requireStepEnv(step map[string]any, name, want string) error {
	env, err := mappingValue(step["env"], "step env")
	if err != nil {
		return err
	}
	value, ok := env[name]
	if !ok {
		return fmt.Errorf("covergate: step env must declare %s", name)
	}
	got, err := stringValue(value, "step env "+name)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("covergate: step env %s = %q, want %q", name, got, want)
	}
	return nil
}

func rejectSecrets(value any, field string) error {
	switch typed := value.(type) {
	case map[string]any:
		if _, ok := typed["secrets"]; ok {
			return fmt.Errorf("covergate: %s must not declare secrets", field)
		}
		for key, item := range typed {
			if err := rejectSecrets(item, field+"."+key); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := rejectSecrets(item, field); err != nil {
				return err
			}
		}
	case string:
		if containsSecretsReference(typed) {
			return fmt.Errorf("covergate: %s must not reference secrets", field)
		}
	}
	return nil
}

func containsSecretsReference(value string) bool {
	for {
		loc := githubExpressionStart.FindStringIndex(value)
		if loc == nil {
			return false
		}
		remainder := value[loc[1]:]
		end := expressionEnd(remainder)
		if end < 0 {
			return secretsReferencePattern.MatchString(remainder)
		}
		if secretsReferencePattern.MatchString(remainder[:end]) {
			return true
		}
		value = remainder[end+2:]
	}
}

func expressionEnd(text string) int {
	quoted := false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\'':
			quoted = !quoted
		case '}':
			if !quoted && strings.HasPrefix(text[i:], "}}") {
				return i
			}
		}
	}
	return -1
}

func rejectContinueOnError(value any, field string) error {
	switch typed := value.(type) {
	case map[string]any:
		if raw, ok := typed["continue-on-error"]; ok {
			flag, err := boolValue(raw, field+" continue-on-error")
			if err != nil {
				return err
			}
			if flag {
				return fmt.Errorf("covergate: %s must not continue on error", field)
			}
		}
		for key, item := range typed {
			if err := rejectContinueOnError(item, field+"."+key); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range typed {
			if err := rejectContinueOnError(item, field); err != nil {
				return err
			}
		}
	}
	return nil
}

func optionalString(mapping map[string]any, key, field string) (string, bool, error) {
	value, ok := mapping[key]
	if !ok {
		return "", false, nil
	}
	text, err := stringValue(value, field)
	if err != nil {
		return "", false, err
	}
	return text, true, nil
}

func nonEmptyLines(value string) []string {
	lines := make([]string, 0)
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type justRecipe struct {
	Name string
	Deps []string
	Body []string
}

// ValidateJustfile enforces the checked-in collector, a mandatory coverage
// recipe that actually writes reports, coverage in `just check`, and recipes
// that avoid POSIX-only shell commands so they run on Windows runners too.
func ValidateJustfile(data []byte) error {
	recipes, err := parseJustfile(string(data))
	if err != nil {
		return err
	}
	coverage, ok := recipes["coverage"]
	if !ok {
		return errors.New("covergate: justfile must define a coverage recipe")
	}
	body := strings.Join(coverage.Body, "\n")
	if strings.Contains(body, coverageToolModule) {
		return errors.New("covergate: core justfile must not depend on github.com/outelier/core/cmd/covergate")
	}
	if err := validateExactCommand(body, localCollectCommand, "coverage recipe"); err != nil {
		return err
	}
	check, ok := recipes["check"]
	if !ok {
		return errors.New("covergate: justfile must define a check recipe")
	}
	hasCoverage := contains(check.Deps, "coverage")
	if !hasCoverage {
		for _, line := range normalizedCommandLines(strings.Join(check.Body, "\n")) {
			if line == "just coverage" {
				hasCoverage = true
				break
			}
		}
	}
	if !hasCoverage {
		return errors.New("covergate: check recipe must include coverage")
	}
	if strings.Contains(string(data), coverageToolModule) {
		return errors.New("covergate: core justfile must not depend on github.com/outelier/core/cmd/covergate")
	}
	return rejectPortableShell(recipes)
}

func parseJustfile(text string) (map[string]justRecipe, error) {
	recipes := make(map[string]justRecipe)
	var current *justRecipe
	for number, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := line != strings.TrimLeft(line, " \t")
		if !indented {
			name, rest, ok := strings.Cut(trimmed, ":")
			if !ok || name == "" || strings.ContainsAny(name, " \t=") {
				current = nil
				continue
			}
			if _, duplicate := recipes[name]; duplicate {
				return nil, fmt.Errorf("covergate: duplicate just recipe %q on line %d", name, number+1)
			}
			recipe := justRecipe{Name: name, Deps: strings.Fields(rest)}
			recipes[name] = recipe
			current = &recipe
			continue
		}
		if current == nil {
			continue
		}
		current.Body = append(current.Body, strings.TrimLeft(line, " \t"))
		updated := &justRecipe{Name: current.Name, Deps: current.Deps, Body: current.Body}
		recipes[current.Name] = *updated
	}
	return recipes, nil
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func rejectPortableShell(recipes map[string]justRecipe) error {
	forbidden := []string{
		"rm -rf", "rm -f", "test -", "[ -", "sudo ", "apt-get ", "chmod ", "grep ", "sed ", "awk ", "find ", "export ",
	}
	for name, recipe := range recipes {
		for _, line := range recipe.Body {
			for _, fragment := range forbidden {
				if strings.Contains(line, fragment) {
					return fmt.Errorf("covergate: just recipe %s is not Windows-compatible (%s)", name, fragment)
				}
			}
			if strings.Contains(line, "$(") || strings.Contains(line, "`") {
				return fmt.Errorf("covergate: just recipe %s uses shell command substitution", name)
			}
		}
	}
	return nil
}
