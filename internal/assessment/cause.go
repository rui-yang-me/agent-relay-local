package assessment

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// UnknownValue marks any omitted, unrecognized, or redacted attribute.
	UnknownValue = "unknown"

	// DefaultMinGroupTasks is the minimum number of independent eligible tasks
	// required before a group can override default routing rules (R03).
	DefaultMinGroupTasks = 10

	// DefaultMinTemplateAnomalyFails is the minimum failed tasks within a single
	// known template before checking for concentrated template anomalies (R07).
	DefaultMinTemplateAnomalyFails = 3

	// DefaultTemplateFailShare is the minimum share of a group's quality failures
	// attributed to one template to isolate that template.
	DefaultTemplateFailShare = 0.70

	// DefaultTemplateFailRate is the minimum failure rate of a template to be
	// isolated as a concentrated anomaly.
	DefaultTemplateFailRate = 0.70

	maxTokenLen      = 64
	maxOpaqueBlobLen = 32
)

// Reason classifies the root cause of an attempt outcome (R01).
type Reason string

const (
	ReasonUnknown        Reason = "unknown"
	ReasonSuccess        Reason = "success"
	ReasonModelQuality   Reason = "model_quality"
	ReasonNetwork        Reason = "network"
	ReasonDNS            Reason = "dns"
	ReasonAuth           Reason = "auth"
	ReasonRateLimit      Reason = "rate_limit"
	ReasonProvider5xx    Reason = "provider_5xx"
	ReasonQuota          Reason = "quota"
	ReasonTool           Reason = "tool"
	ReasonEnvironment    Reason = "environment"
	ReasonLocalResource  Reason = "local_resource"
	ReasonChannel        Reason = "channel"
	ReasonBaseline       Reason = "baseline"
	ReasonTaskDefinition Reason = "task_definition"
	ReasonUserCancel     Reason = "user_cancel"
)

// IsQualityReason reports whether the reason represents model capability/quality.
func (r Reason) IsQualityReason() bool {
	return r == ReasonModelQuality || r == ReasonSuccess
}

// Scope identifies the blast radius of an attributed cause (R01).
type Scope string

const (
	ScopeUnknown     Scope = "unknown"
	ScopeModel       Scope = "model"
	ScopeNetwork     Scope = "network"
	ScopeCredential  Scope = "credential"
	ScopeQuotaGroup  Scope = "quota_group"
	ScopeProvider    Scope = "provider"
	ScopeTool        Scope = "tool"
	ScopeEnvironment Scope = "environment"
	ScopeLocal       Scope = "local"
	ScopeChannel     Scope = "channel"
	ScopeProject     Scope = "project"
	ScopeTask        Scope = "task"
	ScopeTemplate    Scope = "template"
)

// Confidence describes attribution certainty (R01).
type Confidence string

const (
	ConfidenceUnknown   Confidence = "unknown"
	ConfidenceSuspected Confidence = "suspected"
	ConfidenceConfirmed Confidence = "confirmed"
)

// Cause is the unified attribution record for an execution or verification code (R01).
type Cause struct {
	Reason       Reason     `json:"reason"`
	Scope        Scope      `json:"scope"`
	Confidence   Confidence `json:"confidence"`
	EvidenceCode string     `json:"evidence_code"`
	Retryable    bool       `json:"retryable"`
	Eligible     bool       `json:"eligible"`
	Secondary    []Reason   `json:"secondary,omitempty"`
}

// Normalize fills missing defaults and enforces the R01 scoring invariant:
// only confirmed model quality or success outcomes are eligible for quality scoring.
func (c Cause) Normalize() Cause {
	if c.Reason == "" {
		c.Reason = ReasonUnknown
	}
	if c.Scope == "" {
		c.Scope = ScopeUnknown
	}
	if c.Confidence == "" {
		c.Confidence = ConfidenceUnknown
	}
	if code, ok := normalizeErrorCode(c.EvidenceCode); ok {
		c.EvidenceCode = code
	} else {
		c.EvidenceCode = UnknownValue
	}
	c.Eligible = c.Confidence == ConfidenceConfirmed && c.Reason.IsQualityReason()
	if len(c.Secondary) > 0 {
		cp := make([]Reason, len(c.Secondary))
		copy(cp, c.Secondary)
		c.Secondary = cp
	}
	return c
}

// PenalizesQuality reports whether this cause counts as a model quality failure.
func (c Cause) PenalizesQuality() bool {
	return c.Eligible && c.Confidence == ConfidenceConfirmed && c.Reason == ReasonModelQuality
}

// IsSuccess reports whether this cause represents a confirmed eligible pass.
func (c Cause) IsSuccess() bool {
	return c.Eligible && c.Confidence == ConfidenceConfirmed && c.Reason == ReasonSuccess
}

// IsUnknown reports whether attribution is unknown.
func (c Cause) IsUnknown() bool {
	return c.Reason == "" || c.Reason == ReasonUnknown || c.Confidence == "" || c.Confidence == ConfidenceUnknown
}

type causeSpec struct {
	reason     Reason
	scope      Scope
	confidence Confidence
	retryable  bool
	eligible   bool
}

var (
	specNetwork        = causeSpec{ReasonNetwork, ScopeNetwork, ConfidenceConfirmed, true, false}
	specDNS            = causeSpec{ReasonDNS, ScopeNetwork, ConfidenceConfirmed, true, false}
	specAuth           = causeSpec{ReasonAuth, ScopeCredential, ConfidenceConfirmed, false, false}
	specRateLimit      = causeSpec{ReasonRateLimit, ScopeQuotaGroup, ConfidenceConfirmed, true, false}
	specProvider5xx    = causeSpec{ReasonProvider5xx, ScopeProvider, ConfidenceConfirmed, true, false}
	specQuota          = causeSpec{ReasonQuota, ScopeQuotaGroup, ConfidenceConfirmed, false, false}
	specTool           = causeSpec{ReasonTool, ScopeTool, ConfidenceConfirmed, false, false}
	specEnvironment    = causeSpec{ReasonEnvironment, ScopeEnvironment, ConfidenceConfirmed, false, false}
	specLocalResource  = causeSpec{ReasonLocalResource, ScopeLocal, ConfidenceConfirmed, true, false}
	specChannel        = causeSpec{ReasonChannel, ScopeChannel, ConfidenceConfirmed, true, false}
	specBaseline       = causeSpec{ReasonBaseline, ScopeProject, ConfidenceConfirmed, false, false}
	specTaskDefinition = causeSpec{ReasonTaskDefinition, ScopeTask, ConfidenceConfirmed, false, false}
	specUserCancel     = causeSpec{ReasonUserCancel, ScopeTask, ConfidenceConfirmed, false, false}
	specModelQuality   = causeSpec{ReasonModelQuality, ScopeModel, ConfidenceConfirmed, true, true}
	specSuccess        = causeSpec{ReasonSuccess, ScopeModel, ConfidenceConfirmed, false, true}
	specTimeoutUnknown = causeSpec{ReasonUnknown, ScopeUnknown, ConfidenceUnknown, true, false}
)

var causeSpecs = map[string]causeSpec{
	// Network
	"network":             specNetwork,
	"offline":             specNetwork,
	"disconnected":        specNetwork,
	"no_network":          specNetwork,
	"net_error":           specNetwork,
	"network_error":       specNetwork,
	"network_timeout":     specNetwork,
	"network_unavailable": specNetwork, "quota_low": specQuota, "exec_not_found": specTool, "model_unavailable": specProvider5xx,
	"econnrefused":       specNetwork,
	"econnreset":         specNetwork,
	"enetunreach":        specNetwork,
	"ehostunreach":       specNetwork,
	"epipe":              specNetwork,
	"tls_error":          specNetwork,
	"ssl_error":          specNetwork,
	"connection_refused": specNetwork,
	"connection_reset":   specNetwork,
	"connection_timeout": specNetwork,
	"dial_error":         specNetwork,
	"io_timeout":         specNetwork,
	"eof":                specNetwork,

	// DNS
	"dns":            specDNS,
	"dns_error":      specDNS,
	"dns_failure":    specDNS,
	"dns_timeout":    specDNS,
	"nxdomain":       specDNS,
	"enotfound":      specDNS,
	"no_such_host":   specDNS,
	"lookup_failed":  specDNS,
	"resolve_failed": specDNS,

	// Authentication / Credentials
	"auth":                specAuth,
	"auth_error":          specAuth,
	"auth_failed":         specAuth,
	"unauthorized":        specAuth,
	"forbidden":           specAuth,
	"401":                 specAuth,
	"403":                 specAuth,
	"invalid_token":       specAuth,
	"expired_token":       specAuth,
	"token_expired":       specAuth,
	"invalid_api_key":     specAuth,
	"missing_credentials": specAuth,
	"credential_error":    specAuth,
	"permission_denied":   specAuth,
	"unauthenticated":     specAuth,

	// Rate limit (429)
	"429":               specRateLimit,
	"rate_limit":        specRateLimit,
	"rate_limited":      specRateLimit,
	"ratelimit":         specRateLimit,
	"too_many_requests": specRateLimit,
	"throttled":         specRateLimit,
	"throttle":          specRateLimit,
	"rpm_limit":         specRateLimit,
	"tpm_limit":         specRateLimit,
	"concurrency_limit": specRateLimit,

	// Provider 5xx
	"5xx":                   specProvider5xx,
	"provider_5xx":          specProvider5xx,
	"provider_error":        specProvider5xx,
	"provider_unavailable":  specProvider5xx,
	"provider_overloaded":   specProvider5xx,
	"upstream_error":        specProvider5xx,
	"upstream_5xx":          specProvider5xx,
	"internal_server_error": specProvider5xx,
	"bad_gateway":           specProvider5xx,
	"service_unavailable":   specProvider5xx,
	"gateway_timeout":       specProvider5xx,
	"overloaded":            specProvider5xx,

	// Quota / Billing
	"quota":              specQuota,
	"quota_exceeded":     specQuota,
	"quota_exhausted":    specQuota,
	"insufficient_quota": specQuota,
	"billing":            specQuota,
	"billing_limit":      specQuota,
	"budget_exceeded":    specQuota,
	"credit_exhausted":   specQuota,
	"usage_limit":        specQuota,
	"limit_reached":      specQuota,
	"402":                specQuota,

	// Tool
	"tool":              specTool,
	"tool_error":        specTool,
	"tool_failed":       specTool,
	"tool_crash":        specTool,
	"tool_not_found":    specTool,
	"tool_timeout":      specTool,
	"cli_error":         specTool,
	"cli_crash":         specTool,
	"binary_missing":    specTool,
	"exec_error":        specTool,
	"command_not_found": specTool,
	"invalid_flag":      specTool,

	// Environment
	"env":                specEnvironment,
	"environment":        specEnvironment,
	"env_error":          specEnvironment,
	"environment_error":  specEnvironment,
	"test_env":           specEnvironment,
	"test_env_error":     specEnvironment,
	"sandbox_error":      specEnvironment,
	"container_error":    specEnvironment,
	"dependency_missing": specEnvironment,
	"missing_dependency": specEnvironment,
	"port_in_use":        specEnvironment,
	"workspace_error":    specEnvironment,
	"build_env_error":    specEnvironment,

	// Local resources
	"local_resource":      specLocalResource,
	"oom":                 specLocalResource,
	"out_of_memory":       specLocalResource,
	"disk_full":           specLocalResource,
	"enospc":              specLocalResource,
	"no_space":            specLocalResource,
	"cpu_throttled":       specLocalResource,
	"too_many_open_files": specLocalResource,
	"emfile":              specLocalResource,

	// Channel (ACP/CLI transport)
	"channel":         specChannel,
	"channel_error":   specChannel,
	"channel_closed":  specChannel,
	"acp_error":       specChannel,
	"acp_disconnect":  specChannel,
	"rpc_error":       specChannel,
	"transport_error": specChannel,
	"stream_broken":   specChannel,
	"protocol_error":  specChannel,

	// Baseline failure
	"baseline":            specBaseline,
	"baseline_failed":     specBaseline,
	"baseline_broken":     specBaseline,
	"dirty_baseline":      specBaseline,
	"preexisting_failure": specBaseline,
	"base_test_failed":    specBaseline,

	// Task definition
	"task_definition":         specTaskDefinition,
	"task_def":                specTaskDefinition,
	"invalid_task":            specTaskDefinition,
	"bad_task":                specTaskDefinition,
	"ambiguous_task":          specTaskDefinition,
	"missing_requirement":     specTaskDefinition,
	"invalid_input":           specTaskDefinition,
	"invalid_prompt":          specTaskDefinition,
	"bad_request":             specTaskDefinition,
	"400":                     specTaskDefinition,
	"spec_conflict":           specTaskDefinition,
	"missing_target":          specTaskDefinition,
	"context_length_exceeded": specTaskDefinition,
	"prompt_too_long":         specTaskDefinition,
	"input_too_large":         specTaskDefinition,

	// User cancellation
	"user_cancel":       specUserCancel,
	"user_cancelled":    specUserCancel,
	"user_canceled":     specUserCancel,
	"cancelled":         specUserCancel,
	"canceled":          specUserCancel,
	"cancel":            specUserCancel,
	"aborted":           specUserCancel,
	"user_aborted":      specUserCancel,
	"context_canceled":  specUserCancel,
	"context_cancelled": specUserCancel,
	"interrupted":       specUserCancel,
	"sigint":            specUserCancel,

	// Model quality
	"model_quality":       specModelQuality,
	"quality_failed":      specModelQuality,
	"model_error":         specModelQuality,
	"model_wrong_output":  specModelQuality,
	"wrong_output":        specModelQuality,
	"invalid_output":      specModelQuality,
	"output_format_error": specModelQuality,
	"verification_failed": specModelQuality,
	"test_failed":         specModelQuality,
	"assertion_failed":    specModelQuality,
	"compile_error":       specModelQuality,
	"type_error":          specModelQuality,
	"lint_error":          specModelQuality,
	"hallucination":       specModelQuality,
	"incomplete_solution": specModelQuality,
	"patch_failed":        specModelQuality,
	"regression":          specModelQuality,

	// Confirmed pass
	"ok":            specSuccess,
	"pass":          specSuccess,
	"passed":        specSuccess,
	"success":       specSuccess,
	"verified":      specSuccess,
	"verified_pass": specSuccess,
	"accepted":      specSuccess,

	// Ambiguous timeout (retryable but unknown root cause; never penalizes quality)
	"timeout":                   specTimeoutUnknown,
	"deadline_exceeded":         specTimeoutUnknown,
	"context_deadline_exceeded": specTimeoutUnknown,
}

// Attribute maps a raw or canonical evidence/error code to a unified Cause (R01).
// Unrecognized, empty, or unsafe inputs map to ReasonUnknown and never penalize quality.
func Attribute(code string) Cause {
	norm, ok := normalizeErrorCode(code)
	if !ok {
		return Cause{
			Reason:       ReasonUnknown,
			Scope:        ScopeUnknown,
			Confidence:   ConfidenceUnknown,
			EvidenceCode: UnknownValue,
			Retryable:    false,
			Eligible:     false,
		}
	}

	lookup := norm
	suspected := false
	if strings.HasPrefix(lookup, "suspected_") {
		lookup = strings.TrimPrefix(lookup, "suspected_")
		suspected = true
	} else if strings.HasPrefix(lookup, "maybe_") {
		lookup = strings.TrimPrefix(lookup, "maybe_")
		suspected = true
	}

	spec, found := lookupCauseSpec(lookup)
	if !found {
		return Cause{
			Reason:       ReasonUnknown,
			Scope:        ScopeUnknown,
			Confidence:   ConfidenceUnknown,
			EvidenceCode: norm,
			Retryable:    false,
			Eligible:     false,
		}
	}

	c := Cause{
		Reason:       spec.reason,
		Scope:        spec.scope,
		Confidence:   spec.confidence,
		EvidenceCode: norm,
		Retryable:    spec.retryable,
		Eligible:     spec.eligible,
	}
	if suspected {
		c.Confidence = ConfidenceSuspected
		c.Eligible = false
	}
	return c.Normalize()
}

func lookupCauseSpec(key string) (causeSpec, bool) {
	if spec, ok := causeSpecs[key]; ok {
		return spec, true
	}
	trimmed := stripCodePrefix(key)
	if trimmed != key {
		if spec, ok := causeSpecs[trimmed]; ok {
			return spec, true
		}
		if isHTTP5xx(trimmed) {
			return specProvider5xx, true
		}
	}
	if isHTTP5xx(key) {
		return specProvider5xx, true
	}
	return causeSpec{}, false
}

func stripCodePrefix(s string) string {
	prefixes := []string{"http_", "status_", "error_", "err_"}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) && len(s) > len(p) {
			return strings.TrimPrefix(s, p)
		}
	}
	return s
}

func isHTTP5xx(s string) bool {
	return len(s) == 3 && s[0] == '5' && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9'
}

// reasonPriority encodes Section 5 precedence:
// cancellation -> task input & baseline -> local resource -> network/DNS ->
// auth -> provider/quota/rate-limit -> channel -> tool -> environment -> model quality.
var reasonPriority = map[Reason]int{
	ReasonUserCancel:     1,
	ReasonTaskDefinition: 2,
	ReasonBaseline:       3,
	ReasonLocalResource:  4,
	ReasonDNS:            5,
	ReasonNetwork:        6,
	ReasonAuth:           7,
	ReasonQuota:          8,
	ReasonRateLimit:      9,
	ReasonProvider5xx:    10,
	ReasonChannel:        11,
	ReasonTool:           12,
	ReasonEnvironment:    13,
	ReasonModelQuality:   14,
	ReasonSuccess:        15,
	ReasonUnknown:        16,
}

func priorityOf(r Reason) int {
	if p, ok := reasonPriority[r]; ok {
		return p
	}
	return reasonPriority[ReasonUnknown]
}

// AttributeAll attributes multiple evidence codes from a single attempt, choosing
// the highest-precedence root cause and preserving secondary causes (R01).
func AttributeAll(codes ...string) Cause {
	var items []Cause
	for _, raw := range codes {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		items = append(items, Attribute(raw))
	}
	if len(items) == 0 {
		return Attribute("")
	}

	sort.SliceStable(items, func(i, j int) bool {
		pi, pj := priorityOf(items[i].Reason), priorityOf(items[j].Reason)
		if pi != pj {
			return pi < pj
		}
		return confidenceRank(items[i].Confidence) > confidenceRank(items[j].Confidence)
	})

	primary := items[0]
	seen := map[Reason]bool{primary.Reason: true}
	hasUnknown := primary.Reason == ReasonUnknown
	for _, c := range items[1:] {
		if c.Reason == ReasonUnknown {
			hasUnknown = true
		}
		if !seen[c.Reason] {
			seen[c.Reason] = true
			primary.Secondary = append(primary.Secondary, c.Reason)
		}
	}
	// An unexplained co-occurring error downgrades quality certainty to suspected.
	if primary.Reason.IsQualityReason() && hasUnknown {
		primary.Confidence = ConfidenceSuspected
		primary.Eligible = false
	}
	return primary.Normalize()
}

func confidenceRank(c Confidence) int {
	switch c {
	case ConfidenceConfirmed:
		return 3
	case ConfidenceSuspected:
		return 2
	default:
		return 1
	}
}

// TriState represents a boolean feature that distinguishes omitted/unknown from false (R07).
type TriState string

const (
	TriUnknown TriState = "unknown"
	TriFalse   TriState = "false"
	TriTrue    TriState = "true"
)

// TriStateFromBool converts a known bool to TriTrue or TriFalse.
func TriStateFromBool(v bool) TriState {
	if v {
		return TriTrue
	}
	return TriFalse
}

// InputSizeBucket discretizes prompt/input size into comparable buckets (R07).
type InputSizeBucket string

const (
	InputSizeUnknown InputSizeBucket = "unknown"
	InputSizeXS      InputSizeBucket = "xs"
	InputSizeS       InputSizeBucket = "s"
	InputSizeM       InputSizeBucket = "m"
	InputSizeL       InputSizeBucket = "l"
	InputSizeXL      InputSizeBucket = "xl"
)

// BucketInputSize maps input byte size into a coarse comparable bucket.
// Negative sizes are treated as unknown.
func BucketInputSize(bytes int) InputSizeBucket {
	switch {
	case bytes < 0:
		return InputSizeUnknown
	case bytes <= 2048:
		return InputSizeXS
	case bytes <= 16384:
		return InputSizeS
	case bytes <= 65536:
		return InputSizeM
	case bytes <= 262144:
		return InputSizeL
	default:
		return InputSizeXL
	}
}

// BucketInputTokens maps an approximate input token count into a coarse comparable bucket.
// Negative counts are treated as unknown.
func BucketInputTokens(tokens int) InputSizeBucket {
	switch {
	case tokens < 0:
		return InputSizeUnknown
	case tokens <= 512:
		return InputSizeXS
	case tokens <= 4096:
		return InputSizeS
	case tokens <= 16384:
		return InputSizeM
	case tokens <= 65536:
		return InputSizeL
	default:
		return InputSizeXL
	}
}

// FileCountBucket discretizes touched/referenced file counts into comparable buckets (R07).
type FileCountBucket string

const (
	FileBucketUnknown FileCountBucket = "unknown"
	FileBucketZero    FileCountBucket = "0"
	FileBucketSingle  FileCountBucket = "1"
	FileBucketSmall   FileCountBucket = "2-5"
	FileBucketMedium  FileCountBucket = "6-20"
	FileBucketLarge   FileCountBucket = "21+"
)

// BucketFileCount maps a file count into a comparable bucket.
// Negative counts are treated as unknown.
func BucketFileCount(count int) FileCountBucket {
	switch {
	case count < 0:
		return FileBucketUnknown
	case count == 0:
		return FileBucketZero
	case count == 1:
		return FileBucketSingle
	case count <= 5:
		return FileBucketSmall
	case count <= 20:
		return FileBucketMedium
	default:
		return FileBucketLarge
	}
}

// Features captures privacy-safe comparable attributes for grouping and evaluation (R03, R07).
// Raw prompt text, file paths, secrets, and reversible payloads are never retained.
type Features struct {
	// R03 grouping dimensions.
	Kind             string `json:"kind"`
	Complexity       string `json:"complexity"`
	ModelTier        string `json:"model_tier"`
	Tool             string `json:"tool"`
	VerificationMode string `json:"verification_mode"`

	// R07 version, scale, and truncation metadata.
	TemplateVersion     string          `json:"template_version"`
	VerificationVersion string          `json:"verification_version"`
	ToolVersion         string          `json:"tool_version"`
	FileCount           int             `json:"file_count"`
	FileCountKnown      bool            `json:"file_count_known"`
	FileCountBucket     FileCountBucket `json:"file_count_bucket"`
	InputSizeBucket     InputSizeBucket `json:"input_size_bucket"`
	Truncated           TriState        `json:"truncated"`
}

// GroupKey identifies an R03 aggregation cohort.
type GroupKey struct {
	Kind             string `json:"kind"`
	Complexity       string `json:"complexity"`
	ModelTier        string `json:"model_tier"`
	Tool             string `json:"tool"`
	VerificationMode string `json:"verification_mode"`
}

// String returns a canonical representation of GroupKey.
func (k GroupKey) String() string {
	return fmt.Sprintf("%s|%s|%s|%s|%s", k.Kind, k.Complexity, k.ModelTier, k.Tool, k.VerificationMode)
}

// ComparabilityKey captures the full comparable conditions across R03 and R07.
type ComparabilityKey struct {
	GroupKey
	VerificationVersion string          `json:"verification_version"`
	ToolVersion         string          `json:"tool_version"`
	FileCountBucket     FileCountBucket `json:"file_count_bucket"`
	InputSizeBucket     InputSizeBucket `json:"input_size_bucket"`
	Truncated           TriState        `json:"truncated"`
}

// Normalize sanitizes every feature value, redacting unsafe content and marking
// omitted attributes as unknown (R07).
func (f Features) Normalize() Features {
	out := Features{
		Kind:                sanitizeOrUnknown(f.Kind),
		Complexity:          sanitizeOrUnknown(f.Complexity),
		ModelTier:           sanitizeOrUnknown(f.ModelTier),
		Tool:                sanitizeOrUnknown(f.Tool),
		VerificationMode:    sanitizeOrUnknown(f.VerificationMode),
		TemplateVersion:     sanitizeOrUnknown(f.TemplateVersion),
		VerificationVersion: sanitizeOrUnknown(f.VerificationVersion),
		ToolVersion:         sanitizeOrUnknown(f.ToolVersion),
		InputSizeBucket:     normalizeInputSizeBucket(f.InputSizeBucket),
		Truncated:           normalizeTriState(f.Truncated),
	}

	switch {
	case f.FileCount < 0:
		out.FileCount = 0
		out.FileCountKnown = false
		out.FileCountBucket = FileBucketUnknown
	case f.FileCount > 0:
		out.FileCount = f.FileCount
		out.FileCountKnown = true
		out.FileCountBucket = BucketFileCount(f.FileCount)
	case f.FileCountKnown:
		out.FileCount = 0
		out.FileCountKnown = true
		out.FileCountBucket = FileBucketZero
	default:
		out.FileCount = 0
		out.FileCountKnown = false
		out.FileCountBucket = normalizeFileCountBucket(f.FileCountBucket)
	}
	return out
}

// GroupKey returns the normalized R03 aggregation key.
func (f Features) GroupKey() GroupKey {
	n := f.Normalize()
	return GroupKey{
		Kind:             n.Kind,
		Complexity:       n.Complexity,
		ModelTier:        n.ModelTier,
		Tool:             n.Tool,
		VerificationMode: n.VerificationMode,
	}
}

// ComparabilityKey returns the normalized R03+R07 comparability key.
func (f Features) ComparabilityKey() ComparabilityKey {
	n := f.Normalize()
	return ComparabilityKey{
		GroupKey: GroupKey{
			Kind:             n.Kind,
			Complexity:       n.Complexity,
			ModelTier:        n.ModelTier,
			Tool:             n.Tool,
			VerificationMode: n.VerificationMode,
		},
		VerificationVersion: n.VerificationVersion,
		ToolVersion:         n.ToolVersion,
		FileCountBucket:     n.FileCountBucket,
		InputSizeBucket:     n.InputSizeBucket,
		Truncated:           n.Truncated,
	}
}

// IsComparableTo reports whether two feature sets belong to the same comparable cohort.
func (f Features) IsComparableTo(other Features) bool {
	a := f.Normalize()
	b := other.Normalize()
	if a.Kind == UnknownValue || a.Complexity == UnknownValue ||
		a.ModelTier == UnknownValue || a.Tool == UnknownValue ||
		a.VerificationMode == UnknownValue {
		return false
	}
	return a.ComparabilityKey() == b.ComparabilityKey()
}

// AttemptRecord binds a single execution attempt to its task ID, features, and cause (R03).
type AttemptRecord struct {
	TaskID    string   `json:"task_id"`
	AttemptID string   `json:"attempt_id,omitempty"`
	Attempt   int      `json:"attempt,omitempty"`
	Features  Features `json:"features"`
	Cause     Cause    `json:"cause"`
}

// TaskSummary collapses all attempts of one task within a group into a single independent unit (R03).
type TaskSummary struct {
	TaskID          string   `json:"task_id"`
	GroupKey        GroupKey `json:"group_key"`
	Features        Features `json:"features"`
	AttemptCount    int      `json:"attempt_count"`
	ReworkCount     int      `json:"rework_count"`
	FirstCause      Cause    `json:"first_cause"`
	FinalCause      Cause    `json:"final_cause"`
	Eligible        bool     `json:"eligible"`
	QualityFailed   bool     `json:"quality_failed"`
	TemplateVersion string   `json:"template_version"`
}

// TemplateStats tracks task-level outcomes per template version inside a group (R07).
type TemplateStats struct {
	TemplateVersion string  `json:"template_version"`
	UniqueTasks     int     `json:"unique_tasks"`
	EligibleTasks   int     `json:"eligible_tasks"`
	FailedTasks     int     `json:"failed_tasks"`
	FailureRate     float64 `json:"failure_rate"`
	Isolated        bool    `json:"isolated"`
}

// GroupConfig tunes minimum sample thresholds and template anomaly isolation (R03, R07).
type GroupConfig struct {
	MinGroupTasks           int     `json:"min_group_tasks"`
	MinTemplateAnomalyFails int     `json:"min_template_anomaly_fails"`
	TemplateFailShare       float64 `json:"template_fail_share"`
	TemplateFailRate        float64 `json:"template_fail_rate"`
}

// DefaultGroupConfig returns conservative defaults aligned with the design spec.
func DefaultGroupConfig() GroupConfig {
	return GroupConfig{
		MinGroupTasks:           DefaultMinGroupTasks,
		MinTemplateAnomalyFails: DefaultMinTemplateAnomalyFails,
		TemplateFailShare:       DefaultTemplateFailShare,
		TemplateFailRate:        DefaultTemplateFailRate,
	}
}

func (c GroupConfig) withDefaults() GroupConfig {
	def := DefaultGroupConfig()
	if c.MinGroupTasks <= 0 {
		c.MinGroupTasks = def.MinGroupTasks
	}
	if c.MinTemplateAnomalyFails <= 0 {
		c.MinTemplateAnomalyFails = def.MinTemplateAnomalyFails
	}
	if c.TemplateFailShare <= 0 || c.TemplateFailShare > 1 {
		c.TemplateFailShare = def.TemplateFailShare
	}
	if c.TemplateFailRate <= 0 || c.TemplateFailRate > 1 {
		c.TemplateFailRate = def.TemplateFailRate
	}
	return c
}

// GroupAggregate summarizes task-level statistics for an R03 group.
type GroupAggregate struct {
	Key                    GroupKey                 `json:"key"`
	UniqueTasks            int                      `json:"unique_tasks"`
	TotalAttempts          int                      `json:"total_attempts"`
	EligibleTasks          int                      `json:"eligible_tasks"`
	QualityFailedTasks     int                      `json:"quality_failed_tasks"`
	NonQualityTasks        int                      `json:"non_quality_tasks"`
	EffectiveEligibleTasks int                      `json:"effective_eligible_tasks"`
	EffectiveFailedTasks   int                      `json:"effective_failed_tasks"`
	EffectiveFailureRate   float64                  `json:"effective_failure_rate"`
	MinTasks               int                      `json:"min_tasks"`
	UseDefaultRule         bool                     `json:"use_default_rule"`
	FallbackReason         string                   `json:"fallback_reason,omitempty"`
	IsolatedTemplates      []string                 `json:"isolated_templates,omitempty"`
	Templates              map[string]TemplateStats `json:"templates,omitempty"`
	Tasks                  []TaskSummary            `json:"tasks,omitempty"`
}

type taskAttemptEntry struct {
	seq      int
	attempt  int
	features Features
	cause    Cause
}

type groupTaskBucket struct {
	seen    map[string]bool
	entries []taskAttemptEntry
}

// AggregateByGroup collapses attempts into unique task-level observations per R03
// group, isolates concentrated template anomalies (R07), and signals fallback to
// default routing rules when independent eligible task counts are below threshold.
func AggregateByGroup(attempts []AttemptRecord, cfg GroupConfig) map[GroupKey]GroupAggregate {
	cfg = cfg.withDefaults()
	byGroup := make(map[GroupKey]map[string]*groupTaskBucket)

	for seq, rec := range attempts {
		taskID := strings.TrimSpace(rec.TaskID)
		if taskID == "" {
			continue
		}
		feat := rec.Features.Normalize()
		key := feat.GroupKey()
		cause := rec.Cause.Normalize()

		tasks, ok := byGroup[key]
		if !ok {
			tasks = make(map[string]*groupTaskBucket)
			byGroup[key] = tasks
		}
		bucket, ok := tasks[taskID]
		if !ok {
			bucket = &groupTaskBucket{seen: make(map[string]bool)}
			tasks[taskID] = bucket
		}

		if dedup := attemptDedupKey(rec.AttemptID, rec.Attempt, feat.VerificationVersion); dedup != "" {
			if bucket.seen[dedup] {
				continue
			}
			bucket.seen[dedup] = true
		}
		bucket.entries = append(bucket.entries, taskAttemptEntry{
			seq:      seq,
			attempt:  rec.Attempt,
			features: feat,
			cause:    cause,
		})
	}

	result := make(map[GroupKey]GroupAggregate, len(byGroup))
	for key, tasks := range byGroup {
		agg := GroupAggregate{
			Key:       key,
			MinTasks:  cfg.MinGroupTasks,
			Templates: make(map[string]TemplateStats),
		}

		taskIDs := make([]string, 0, len(tasks))
		for id := range tasks {
			taskIDs = append(taskIDs, id)
		}
		sort.Strings(taskIDs)

		for _, id := range taskIDs {
			b := tasks[id]
			sort.SliceStable(b.entries, func(i, j int) bool {
				if b.entries[i].attempt > 0 && b.entries[j].attempt > 0 && b.entries[i].attempt != b.entries[j].attempt {
					return b.entries[i].attempt < b.entries[j].attempt
				}
				return b.entries[i].seq < b.entries[j].seq
			})

			first := b.entries[0]
			last := b.entries[len(b.entries)-1]
			summary := TaskSummary{
				TaskID:          id,
				GroupKey:        key,
				Features:        last.features,
				AttemptCount:    len(b.entries),
				ReworkCount:     len(b.entries) - 1,
				FirstCause:      first.cause,
				FinalCause:      last.cause,
				Eligible:        last.cause.Eligible,
				QualityFailed:   last.cause.PenalizesQuality(),
				TemplateVersion: last.features.TemplateVersion,
			}

			agg.Tasks = append(agg.Tasks, summary)
			agg.UniqueTasks++
			agg.TotalAttempts += summary.AttemptCount
			if summary.Eligible {
				agg.EligibleTasks++
				if summary.QualityFailed {
					agg.QualityFailedTasks++
				}
			} else {
				agg.NonQualityTasks++
			}

			ts := agg.Templates[summary.TemplateVersion]
			ts.TemplateVersion = summary.TemplateVersion
			ts.UniqueTasks++
			if summary.Eligible {
				ts.EligibleTasks++
				if summary.QualityFailed {
					ts.FailedTasks++
				}
			}
			agg.Templates[summary.TemplateVersion] = ts
		}

		// Compute per-template failure rates and isolate concentrated anomalies.
		tplNames := make([]string, 0, len(agg.Templates))
		for tpl := range agg.Templates {
			tplNames = append(tplNames, tpl)
		}
		sort.Strings(tplNames)

		isolatedEligible := 0
		isolatedFailed := 0
		for _, tpl := range tplNames {
			ts := agg.Templates[tpl]
			if ts.EligibleTasks > 0 {
				ts.FailureRate = float64(ts.FailedTasks) / float64(ts.EligibleTasks)
			}
			if tpl != UnknownValue && agg.QualityFailedTasks > 0 && ts.FailedTasks >= cfg.MinTemplateAnomalyFails {
				share := float64(ts.FailedTasks) / float64(agg.QualityFailedTasks)
				otherEligible := agg.EligibleTasks - ts.EligibleTasks
				otherFailed := agg.QualityFailedTasks - ts.FailedTasks
				isolatedByRate := otherEligible == 0
				if otherEligible > 0 {
					otherRate := float64(otherFailed) / float64(otherEligible)
					isolatedByRate = otherRate < ts.FailureRate*0.5
				}
				if share >= cfg.TemplateFailShare && ts.FailureRate >= cfg.TemplateFailRate && isolatedByRate {
					ts.Isolated = true
					agg.IsolatedTemplates = append(agg.IsolatedTemplates, tpl)
					isolatedEligible += ts.EligibleTasks
					isolatedFailed += ts.FailedTasks
				}
			}
			agg.Templates[tpl] = ts
		}

		agg.EffectiveEligibleTasks = agg.EligibleTasks - isolatedEligible
		agg.EffectiveFailedTasks = agg.QualityFailedTasks - isolatedFailed
		if agg.EffectiveEligibleTasks > 0 {
			agg.EffectiveFailureRate = float64(agg.EffectiveFailedTasks) / float64(agg.EffectiveEligibleTasks)
		}
		if agg.EffectiveEligibleTasks < cfg.MinGroupTasks {
			agg.UseDefaultRule = true
			if len(agg.IsolatedTemplates) > 0 && (agg.EligibleTasks >= cfg.MinGroupTasks || agg.EffectiveEligibleTasks == 0) {
				agg.FallbackReason = "template_anomaly_isolated"
			} else {
				agg.FallbackReason = "insufficient_tasks"
			}
		}

		result[key] = agg
	}
	return result
}

func attemptDedupKey(attemptID string, attempt int, verificationVersion string) string {
	id := strings.TrimSpace(attemptID)
	if id != "" {
		return "id:" + id + "|" + verificationVersion
	}
	if attempt > 0 {
		return fmt.Sprintf("n:%d|%s", attempt, verificationVersion)
	}
	return ""
}

// SanitizeFeatureToken validates and normalizes a privacy-safe feature identifier (R07).
// Paths, secrets, multi-word prose, and opaque high-entropy blobs are rejected.
func SanitizeFeatureToken(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxTokenLen {
		return UnknownValue, false
	}
	lower := strings.ToLower(s)
	if looksLikeSecretValue(lower) || containsSecretKeyword(lower) {
		return UnknownValue, false
	}
	if strings.Contains(lower, "..") || lower[0] == '.' || lower[len(lower)-1] == '.' {
		return UnknownValue, false
	}
	for i := 0; i < len(lower); i++ {
		b := lower[i]
		if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-') {
			return UnknownValue, false
		}
	}
	if len(lower) >= maxOpaqueBlobLen && !strings.ContainsAny(lower, "._-") {
		return UnknownValue, false
	}
	return lower, true
}

func sanitizeOrUnknown(raw string) string {
	if tok, ok := SanitizeFeatureToken(raw); ok {
		return tok
	}
	return UnknownValue
}

// normalizeErrorCode sanitizes an evidence/error code for R01 attribution.
// Unlike feature tokens, canonical auth error names (e.g. invalid_api_key) are allowed,
// while actual secret values, paths, and long prose are still rejected.
func normalizeErrorCode(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxTokenLen {
		return UnknownValue, false
	}
	if strings.ContainsAny(s, "/\\:=?&@\n\r\t") {
		return UnknownValue, false
	}
	lower := strings.ToLower(s)
	if looksLikeSecretValue(lower) {
		return UnknownValue, false
	}

	spaces := 0
	var b strings.Builder
	b.Grow(len(lower))
	prevUnderscore := false
	for i := 0; i < len(lower); i++ {
		ch := lower[i]
		switch {
		case (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.':
			b.WriteByte(ch)
			prevUnderscore = false
		case ch == '_' || ch == '-' || ch == ' ':
			if ch == ' ' {
				spaces++
				if spaces > 2 {
					return UnknownValue, false
				}
			}
			if !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
		default:
			return UnknownValue, false
		}
	}
	out := strings.Trim(b.String(), "_.")
	if out == "" || strings.Contains(out, "..") {
		return UnknownValue, false
	}
	if len(out) >= maxOpaqueBlobLen && !strings.ContainsAny(out, "_.") {
		return UnknownValue, false
	}
	return out, true
}

var secretPrefixes = []string{
	"sk-", "sk_", "pk_",
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_",
	"glpat-", "xoxb-", "xoxp-", "xoxa-",
	"akia", "asia", "aiza", "ya29.", "eyj",
}

var secretKeywords = []string{
	"secret", "password", "passwd", "private_key",
	"api_key", "apikey", "access_token", "refresh_token",
	"auth_token", "bearer",
}

func looksLikeSecretValue(lower string) bool {
	for _, p := range secretPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

func containsSecretKeyword(lower string) bool {
	for _, kw := range secretKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func normalizeInputSizeBucket(b InputSizeBucket) InputSizeBucket {
	switch b {
	case InputSizeXS, InputSizeS, InputSizeM, InputSizeL, InputSizeXL, InputSizeUnknown:
		return b
	default:
		return InputSizeUnknown
	}
}

func normalizeFileCountBucket(b FileCountBucket) FileCountBucket {
	switch b {
	case FileBucketZero, FileBucketSingle, FileBucketSmall, FileBucketMedium, FileBucketLarge, FileBucketUnknown:
		return b
	default:
		return FileBucketUnknown
	}
}

func normalizeTriState(t TriState) TriState {
	switch t {
	case TriTrue, TriFalse, TriUnknown:
		return t
	default:
		return TriUnknown
	}
}
