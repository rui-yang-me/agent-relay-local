package assessment

import (
	"fmt"
	"strings"
	"testing"
)

func TestAttributeNonQualityNeverPenalizes(t *testing.T) {
	cases := []struct {
		code      string
		reason    Reason
		scope     Scope
		conf      Confidence
		retryable bool
	}{
		{"network", ReasonNetwork, ScopeNetwork, ConfidenceConfirmed, true},
		{"offline", ReasonNetwork, ScopeNetwork, ConfidenceConfirmed, true},
		{"ECONNRESET", ReasonNetwork, ScopeNetwork, ConfidenceConfirmed, true},
		{"dns", ReasonDNS, ScopeNetwork, ConfidenceConfirmed, true},
		{"enotfound", ReasonDNS, ScopeNetwork, ConfidenceConfirmed, true},
		{"dns_timeout", ReasonDNS, ScopeNetwork, ConfidenceConfirmed, true},
		{"auth", ReasonAuth, ScopeCredential, ConfidenceConfirmed, false},
		{"http_401", ReasonAuth, ScopeCredential, ConfidenceConfirmed, false},
		{"403", ReasonAuth, ScopeCredential, ConfidenceConfirmed, false},
		{"invalid_api_key", ReasonAuth, ScopeCredential, ConfidenceConfirmed, false},
		{"429", ReasonRateLimit, ScopeQuotaGroup, ConfidenceConfirmed, true},
		{"HTTP-429", ReasonRateLimit, ScopeQuotaGroup, ConfidenceConfirmed, true},
		{"rate_limit", ReasonRateLimit, ScopeQuotaGroup, ConfidenceConfirmed, true},
		{"5xx", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"500", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"http_502", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"503", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"504", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"529", ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true},
		{"quota", ReasonQuota, ScopeQuotaGroup, ConfidenceConfirmed, false},
		{"quota_exceeded", ReasonQuota, ScopeQuotaGroup, ConfidenceConfirmed, false},
		{"insufficient_quota", ReasonQuota, ScopeQuotaGroup, ConfidenceConfirmed, false},
		{"tool", ReasonTool, ScopeTool, ConfidenceConfirmed, false},
		{"tool_crash", ReasonTool, ScopeTool, ConfidenceConfirmed, false},
		{"environment", ReasonEnvironment, ScopeEnvironment, ConfidenceConfirmed, false},
		{"sandbox_error", ReasonEnvironment, ScopeEnvironment, ConfidenceConfirmed, false},
		{"local_resource", ReasonLocalResource, ScopeLocal, ConfidenceConfirmed, true},
		{"oom", ReasonLocalResource, ScopeLocal, ConfidenceConfirmed, true},
		{"channel", ReasonChannel, ScopeChannel, ConfidenceConfirmed, true},
		{"acp_error", ReasonChannel, ScopeChannel, ConfidenceConfirmed, true},
		{"baseline_failed", ReasonBaseline, ScopeProject, ConfidenceConfirmed, false},
		{"task_definition", ReasonTaskDefinition, ScopeTask, ConfidenceConfirmed, false},
		{"context_length_exceeded", ReasonTaskDefinition, ScopeTask, ConfidenceConfirmed, false},
		{"400", ReasonTaskDefinition, ScopeTask, ConfidenceConfirmed, false},
		{"user_cancel", ReasonUserCancel, ScopeTask, ConfidenceConfirmed, false},
		{"context canceled", ReasonUserCancel, ScopeTask, ConfidenceConfirmed, false},
		{"", ReasonUnknown, ScopeUnknown, ConfidenceUnknown, false},
		{"unknown", ReasonUnknown, ScopeUnknown, ConfidenceUnknown, false},
		{"timeout", ReasonUnknown, ScopeUnknown, ConfidenceUnknown, true},
		{"unrecognized_code_xyz", ReasonUnknown, ScopeUnknown, ConfidenceUnknown, false},
	}

	for _, tc := range cases {
		got := Attribute(tc.code)
		if got.Reason != tc.reason {
			t.Errorf("Attribute(%q).Reason = %q, want %q", tc.code, got.Reason, tc.reason)
		}
		if got.Scope != tc.scope {
			t.Errorf("Attribute(%q).Scope = %q, want %q", tc.code, got.Scope, tc.scope)
		}
		if got.Confidence != tc.conf {
			t.Errorf("Attribute(%q).Confidence = %q, want %q", tc.code, got.Confidence, tc.conf)
		}
		if got.Retryable != tc.retryable {
			t.Errorf("Attribute(%q).Retryable = %v, want %v", tc.code, got.Retryable, tc.retryable)
		}
		if got.Eligible {
			t.Errorf("Attribute(%q).Eligible = true, want false", tc.code)
		}
		if got.PenalizesQuality() {
			t.Errorf("Attribute(%q).PenalizesQuality() = true, want false", tc.code)
		}
	}
}

func TestAttributeQualityAndConfidence(t *testing.T) {
	q := Attribute("test_failed")
	if q.Reason != ReasonModelQuality || q.Scope != ScopeModel || q.Confidence != ConfidenceConfirmed || !q.Eligible || !q.PenalizesQuality() {
		t.Fatalf("unexpected confirmed quality cause: %+v", q)
	}

	sus := Attribute("suspected_test_failed")
	if sus.Reason != ReasonModelQuality || sus.Confidence != ConfidenceSuspected || sus.Eligible || sus.PenalizesQuality() {
		t.Fatalf("suspected quality cause must not score: %+v", sus)
	}

	ok := Attribute("verified_pass")
	if ok.Reason != ReasonSuccess || ok.Confidence != ConfidenceConfirmed || !ok.Eligible || !ok.IsSuccess() || ok.PenalizesQuality() {
		t.Fatalf("unexpected success cause: %+v", ok)
	}
}

func TestAttributeRedactsUnsafeEvidence(t *testing.T) {
	unsafeInputs := []string{
		"/Users/alice/repo/main.go",
		"C:\\Users\\alice\\secret.txt",
		"sk-proj-1234567890abcdef",
		"ghp_1234567890abcdef",
		"error happened because prompt had too many details here",
	}
	for _, raw := range unsafeInputs {
		got := Attribute(raw)
		if got.Reason != ReasonUnknown || got.EvidenceCode != UnknownValue || got.Eligible {
			t.Errorf("Attribute(%q) = %+v, want redacted unknown", raw, got)
		}
	}
}

func TestAttributeAllPrecedenceAndMultiCause(t *testing.T) {
	c := AttributeAll("test_failed", "baseline_failed")
	if c.Reason != ReasonBaseline || c.Eligible || c.PenalizesQuality() {
		t.Fatalf("baseline failure must take precedence over quality: %+v", c)
	}
	if len(c.Secondary) != 1 || c.Secondary[0] != ReasonModelQuality {
		t.Fatalf("unexpected secondary causes: %+v", c.Secondary)
	}

	multi := AttributeAll("model_quality", "429", "dns_error")
	if multi.Reason != ReasonDNS || multi.Eligible {
		t.Fatalf("dns must take precedence: %+v", multi)
	}
	if len(multi.Secondary) != 2 || multi.Secondary[0] != ReasonRateLimit || multi.Secondary[1] != ReasonModelQuality {
		t.Fatalf("unexpected multi secondary causes: %+v", multi.Secondary)
	}

	withUnknown := AttributeAll("test_failed", "mystery_err")
	if withUnknown.Reason != ReasonModelQuality || withUnknown.Confidence != ConfidenceSuspected || withUnknown.Eligible {
		t.Fatalf("unknown co-occurring error must downgrade quality confidence: %+v", withUnknown)
	}

	same := AttributeAll("test_failed", "lint_error", "")
	if same.Reason != ReasonModelQuality || !same.Eligible || !same.PenalizesQuality() || len(same.Secondary) != 0 {
		t.Fatalf("pure confirmed quality causes should remain eligible: %+v", same)
	}
}

func TestCauseNormalizeEnforcesScoringInvariant(t *testing.T) {
	c1 := Cause{Reason: ReasonRateLimit, Confidence: ConfidenceConfirmed, Eligible: true}.Normalize()
	if c1.Eligible || c1.PenalizesQuality() {
		t.Fatalf("non-quality cause must never be eligible: %+v", c1)
	}
	c2 := Cause{Reason: ReasonModelQuality, Confidence: ConfidenceSuspected, Eligible: true}.Normalize()
	if c2.Eligible || c2.PenalizesQuality() {
		t.Fatalf("suspected cause must never be eligible: %+v", c2)
	}
}

func TestBucketingFunctions(t *testing.T) {
	sizeCases := []struct {
		bytes int
		want  InputSizeBucket
	}{
		{-1, InputSizeUnknown},
		{0, InputSizeXS},
		{2048, InputSizeXS},
		{2049, InputSizeS},
		{16384, InputSizeS},
		{16385, InputSizeM},
		{65536, InputSizeM},
		{65537, InputSizeL},
		{262144, InputSizeL},
		{262145, InputSizeXL},
	}
	for _, tc := range sizeCases {
		if got := BucketInputSize(tc.bytes); got != tc.want {
			t.Errorf("BucketInputSize(%d) = %q, want %q", tc.bytes, got, tc.want)
		}
	}

	tokenCases := []struct {
		tokens int
		want   InputSizeBucket
	}{
		{-5, InputSizeUnknown},
		{0, InputSizeXS},
		{512, InputSizeXS},
		{4096, InputSizeS},
		{16384, InputSizeM},
		{65536, InputSizeL},
		{65537, InputSizeXL},
	}
	for _, tc := range tokenCases {
		if got := BucketInputTokens(tc.tokens); got != tc.want {
			t.Errorf("BucketInputTokens(%d) = %q, want %q", tc.tokens, got, tc.want)
		}
	}

	fileCases := []struct {
		count int
		want  FileCountBucket
	}{
		{-1, FileBucketUnknown},
		{0, FileBucketZero},
		{1, FileBucketSingle},
		{2, FileBucketSmall},
		{5, FileBucketSmall},
		{6, FileBucketMedium},
		{20, FileBucketMedium},
		{21, FileBucketLarge},
	}
	for _, tc := range fileCases {
		if got := BucketFileCount(tc.count); got != tc.want {
			t.Errorf("BucketFileCount(%d) = %q, want %q", tc.count, got, tc.want)
		}
	}
}

func TestFeaturesNormalizeDefaultsAndPrivacy(t *testing.T) {
	empty := Features{}.Normalize()
	if empty.Kind != UnknownValue || empty.Complexity != UnknownValue || empty.ModelTier != UnknownValue ||
		empty.Tool != UnknownValue || empty.VerificationMode != UnknownValue ||
		empty.TemplateVersion != UnknownValue || empty.VerificationVersion != UnknownValue ||
		empty.ToolVersion != UnknownValue || empty.FileCountKnown ||
		empty.FileCountBucket != FileBucketUnknown || empty.InputSizeBucket != InputSizeUnknown ||
		empty.Truncated != TriUnknown {
		t.Fatalf("omitted features must normalize to unknown: %+v", empty)
	}

	zeroFiles := Features{FileCount: 0, FileCountKnown: true}.Normalize()
	if !zeroFiles.FileCountKnown || zeroFiles.FileCountBucket != FileBucketZero {
		t.Fatalf("explicit zero file count not preserved: %+v", zeroFiles)
	}

	unsafe := Features{
		Kind:                "fix bug in /Users/alice/main.go",
		Complexity:          "../etc/passwd",
		ModelTier:           "sk-proj-secret123456",
		Tool:                "my_api_key_v1",
		VerificationMode:    "eyJhbGciOiJIUzI1NiJ9.a.b",
		TemplateVersion:     "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4",
		VerificationVersion: strings.Repeat("a", 65),
		ToolVersion:         "C:\\tools\\cli.exe",
		FileCount:           -3,
	}.Normalize()

	if unsafe.Kind != UnknownValue || unsafe.Complexity != UnknownValue || unsafe.ModelTier != UnknownValue ||
		unsafe.Tool != UnknownValue || unsafe.VerificationMode != UnknownValue ||
		unsafe.TemplateVersion != UnknownValue || unsafe.VerificationVersion != UnknownValue ||
		unsafe.ToolVersion != UnknownValue || unsafe.FileCountBucket != FileBucketUnknown {
		t.Fatalf("unsafe feature values were not redacted: %+v", unsafe)
	}
}

func TestFeaturesComparability(t *testing.T) {
	base := Features{
		Kind:                "code",
		Complexity:          "standard",
		ModelTier:           "helium_high",
		Tool:                "codex",
		VerificationMode:    "unit_test",
		TemplateVersion:     "tpl_v1",
		VerificationVersion: "ver_v1",
		ToolVersion:         "1.2.0",
		FileCount:           3,
		InputSizeBucket:     BucketInputSize(20000),
		Truncated:           TriStateFromBool(false),
	}

	sameOtherTpl := base
	sameOtherTpl.TemplateVersion = "tpl_v2"
	if !base.IsComparableTo(sameOtherTpl) {
		t.Fatalf("features differing only in template version should be comparable")
	}

	diffTrunc := base
	diffTrunc.Truncated = TriTrue
	if base.IsComparableTo(diffTrunc) {
		t.Fatalf("truncated and non-truncated inputs must not be comparable")
	}

	diffSize := base
	diffSize.InputSizeBucket = InputSizeXL
	if base.IsComparableTo(diffSize) {
		t.Fatalf("different input size buckets must not be comparable")
	}

	diffVer := base
	diffVer.VerificationVersion = "ver_v2"
	if base.IsComparableTo(diffVer) {
		t.Fatalf("different verification versions must not be comparable")
	}

	missingCore := base
	missingCore.Kind = ""
	if missingCore.IsComparableTo(missingCore) {
		t.Fatalf("features with unknown core R03 dimension must not be comparable")
	}
}

func TestAggregateByGroupTaskAttemptSeparationAndFallback(t *testing.T) {
	feat := Features{
		Kind:                "code",
		Complexity:          "standard",
		ModelTier:           "helium_high",
		Tool:                "codex",
		VerificationMode:    "unit_test",
		TemplateVersion:     "tpl_a",
		VerificationVersion: "ver_v1",
		FileCount:           2,
		InputSizeBucket:     InputSizeM,
		Truncated:           TriFalse,
	}

	// One task reworked 5 times plus a duplicate attempt event must count as 1 task.
	var attempts []AttemptRecord
	for i := 1; i <= 5; i++ {
		attempts = append(attempts, AttemptRecord{
			TaskID:    "task-rework",
			AttemptID: fmt.Sprintf("a-%d", i),
			Attempt:   i,
			Features:  feat,
			Cause:     Attribute("test_failed"),
		})
	}
	attempts = append(attempts, AttemptRecord{
		TaskID:    "task-rework",
		AttemptID: "a-5",
		Attempt:   5,
		Features:  feat,
		Cause:     Attribute("test_failed"),
	})

	groups := AggregateByGroup(attempts, DefaultGroupConfig())
	agg, ok := groups[feat.GroupKey()]
	if !ok {
		t.Fatalf("missing group %s", feat.GroupKey())
	}
	if agg.UniqueTasks != 1 || agg.TotalAttempts != 5 || agg.EligibleTasks != 1 || agg.QualityFailedTasks != 1 {
		t.Fatalf("expected 1 unique task across 5 attempts: %+v", agg)
	}
	if len(agg.Tasks) != 1 || agg.Tasks[0].ReworkCount != 4 {
		t.Fatalf("expected ReworkCount=4: %+v", agg.Tasks)
	}
	if !agg.UseDefaultRule || agg.FallbackReason != "insufficient_tasks" {
		t.Fatalf("low-sample group must fall back to default rule: %+v", agg)
	}

	// Out-of-order attempts where attempt 1 failed and attempt 2 passed.
	outOfOrder := []AttemptRecord{
		{TaskID: "t-ooo", Attempt: 2, Features: feat, Cause: Attribute("verified_pass")},
		{TaskID: "t-ooo", Attempt: 1, Features: feat, Cause: Attribute("test_failed")},
	}
	groups2 := AggregateByGroup(outOfOrder, DefaultGroupConfig())
	agg2 := groups2[feat.GroupKey()]
	if agg2.Tasks[0].FirstCause.Reason != ReasonModelQuality || !agg2.Tasks[0].FinalCause.IsSuccess() || agg2.QualityFailedTasks != 0 {
		t.Fatalf("out-of-order attempts not collapsed by attempt order: %+v", agg2.Tasks[0])
	}

	// Non-quality failures (429/DNS) do not count as eligible quality samples.
	var infraAttempts []AttemptRecord
	for i := 0; i < 12; i++ {
		code := "429"
		if i%2 == 1 {
			code = "dns_error"
		}
		infraAttempts = append(infraAttempts, AttemptRecord{
			TaskID:   fmt.Sprintf("infra-%d", i),
			Attempt:  1,
			Features: feat,
			Cause:    Attribute(code),
		})
	}
	infraAgg := AggregateByGroup(infraAttempts, DefaultGroupConfig())[feat.GroupKey()]
	if infraAgg.UniqueTasks != 12 || infraAgg.EligibleTasks != 0 || infraAgg.QualityFailedTasks != 0 || infraAgg.NonQualityTasks != 12 || !infraAgg.UseDefaultRule {
		t.Fatalf("non-quality failures must not penalize quality or satisfy sample threshold: %+v", infraAgg)
	}
}

func TestAggregateByGroupTemplateAnomalyIsolation(t *testing.T) {
	makeFeat := func(tpl string) Features {
		return Features{
			Kind:                "code",
			Complexity:          "standard",
			ModelTier:           "helium_high",
			Tool:                "codex",
			VerificationMode:    "unit_test",
			TemplateVersion:     tpl,
			VerificationVersion: "ver_v1",
			FileCount:           2,
			InputSizeBucket:     InputSizeM,
			Truncated:           TriFalse,
		}
	}
	key := makeFeat("tpl_any").GroupKey()

	// Case 1: 10 failed tasks all from one template -> isolated, fallback to default rule.
	var singleTpl []AttemptRecord
	for i := 0; i < 10; i++ {
		singleTpl = append(singleTpl, AttemptRecord{
			TaskID:   fmt.Sprintf("s-%d", i),
			Attempt:  1,
			Features: makeFeat("tpl_broken_v1"),
			Cause:    Attribute("test_failed"),
		})
	}
	agg1 := AggregateByGroup(singleTpl, DefaultGroupConfig())[key]
	if len(agg1.IsolatedTemplates) != 1 || agg1.IsolatedTemplates[0] != "tpl_broken_v1" {
		t.Fatalf("expected tpl_broken_v1 isolated: %+v", agg1.IsolatedTemplates)
	}
	if agg1.EffectiveEligibleTasks != 0 || !agg1.UseDefaultRule || agg1.FallbackReason != "template_anomaly_isolated" {
		t.Fatalf("single-template failure burst must isolate and fall back: %+v", agg1)
	}

	// Case 2: broken template (8/8 fail) alongside healthy template (10/10 pass) ->
	// broken template isolated, healthy cohort remains valid.
	var mixed []AttemptRecord
	for i := 0; i < 8; i++ {
		mixed = append(mixed, AttemptRecord{
			TaskID:   fmt.Sprintf("bad-%d", i),
			Attempt:  1,
			Features: makeFeat("tpl_broken_v1"),
			Cause:    Attribute("test_failed"),
		})
	}
	for i := 0; i < 10; i++ {
		mixed = append(mixed, AttemptRecord{
			TaskID:   fmt.Sprintf("ok-%d", i),
			Attempt:  1,
			Features: makeFeat("tpl_healthy_v2"),
			Cause:    Attribute("verified_pass"),
		})
	}
	agg2 := AggregateByGroup(mixed, DefaultGroupConfig())[key]
	if len(agg2.IsolatedTemplates) != 1 || agg2.IsolatedTemplates[0] != "tpl_broken_v1" {
		t.Fatalf("expected tpl_broken_v1 isolated in mixed group: %+v", agg2)
	}
	if agg2.EffectiveEligibleTasks != 10 || agg2.EffectiveFailedTasks != 0 || agg2.UseDefaultRule {
		t.Fatalf("healthy cohort should remain active after template isolation: %+v", agg2)
	}

	// Case 3: failures distributed across 3 templates -> real model degradation, not isolated.
	var distributed []AttemptRecord
	tpls := []string{"tpl_a", "tpl_b", "tpl_c"}
	for ti, tpl := range tpls {
		for i := 0; i < 4; i++ {
			code := "test_failed"
			if i == 3 {
				code = "verified_pass"
			}
			distributed = append(distributed, AttemptRecord{
				TaskID:   fmt.Sprintf("d-%d-%d", ti, i),
				Attempt:  1,
				Features: makeFeat(tpl),
				Cause:    Attribute(code),
			})
		}
	}
	agg3 := AggregateByGroup(distributed, DefaultGroupConfig())[key]
	if len(agg3.IsolatedTemplates) != 0 || agg3.EffectiveEligibleTasks != 12 || agg3.EffectiveFailedTasks != 9 || agg3.UseDefaultRule {
		t.Fatalf("distributed failures across templates must not be isolated: %+v", agg3)
	}
}
