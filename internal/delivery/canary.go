package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
	"github.com/1055373165/Agent-Runtime/internal/verify"
)

type HTTPProbeSpec struct {
	Name           string
	Method         string
	Path           string
	ExpectedStatus int
	MustContain    []string
	MaxLatencyMS   int64
}

type CanaryConfig struct {
	BaseURL         string
	Probes          []HTTPProbeSpec
	Rounds          int
	RoundInterval   time.Duration
	RequestTimeout  time.Duration
	RollbackCommand string
	UIVerifyScript  string
	ArtifactsDir    string
	HTTPClient      *http.Client
}

type CanaryVerifier struct {
	Runner *sandbox.Runner
}

func NewCanaryVerifier(runner *sandbox.Runner) *CanaryVerifier {
	return &CanaryVerifier{Runner: runner}
}

func (v *CanaryVerifier) Verify(ctx context.Context, cfg CanaryConfig) (domain.CanaryReport, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return domain.CanaryReport{}, errors.New("canary base URL is required")
	}

	rounds := cfg.Rounds
	if rounds <= 0 {
		rounds = 2
	}
	reqTimeout := cfg.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = 10 * time.Second
	}

	probes := cfg.Probes
	if len(probes) == 0 {
		probes = []HTTPProbeSpec{
			{Name: "health", Method: http.MethodGet, Path: "/health", ExpectedStatus: http.StatusOK, MaxLatencyMS: 2000},
		}
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: reqTimeout}
	}

	started := time.Now()
	report := domain.CanaryReport{
		BaseURL:   baseURL,
		Rounds:    rounds,
		Passed:    true,
		CheckedAt: started.UTC(),
	}

	for round := 1; round <= rounds; round++ {
		for _, spec := range probes {
			res := executeHTTPProbe(ctx, httpClient, baseURL, round, spec)
			report.Probes = append(report.Probes, res)
			if !res.Passed {
				report.Passed = false
			}
		}
		if !report.Passed {
			break
		}
		if round < rounds && cfg.RoundInterval > 0 {
			select {
			case <-ctx.Done():
				report.Passed = false
				report.DurationMS = time.Since(started).Milliseconds()
				return report, ctx.Err()
			case <-time.After(cfg.RoundInterval):
			}
		}
	}

	if report.Passed && strings.TrimSpace(cfg.UIVerifyScript) != "" && v.Runner != nil {
		factory := verify.NewFactory(v.Runner, nil)
		factory.UIVerifyScript = cfg.UIVerifyScript
		factory.UIVerifyURL = baseURL
		factory.ArtifactsDir = cfg.ArtifactsDir
		bundle, err := factory.Run(ctx, "canary", "canary-ui")
		if err != nil {
			report.Passed = false
		} else if len(bundle.Checks) > 0 {
			uiCheck := bundle.Checks[0]
			report.UICheck = &uiCheck
			if !uiCheck.Passed {
				report.Passed = false
			}
		}
	}

	if !report.Passed && strings.TrimSpace(cfg.RollbackCommand) != "" && v.Runner != nil {
		rbRes, rbErr := v.Runner.RunShell(ctx, cfg.RollbackCommand, 60*time.Second, false)
		report.RolledBack = rbErr == nil && rbRes.ExitCode == 0
		if rbErr != nil {
			report.RollbackOutput = fmt.Sprintf("rollback execution error: %v", rbErr)
		} else {
			report.RollbackOutput = strings.TrimSpace(rbRes.Stdout + "\n" + rbRes.Stderr)
		}
	}

	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

func executeHTTPProbe(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	round int,
	spec HTTPProbeSpec,
) domain.HTTPProbeResult {
	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = http.MethodGet
	}
	path := spec.Path
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	targetURL := baseURL + path
	expectedStatus := spec.ExpectedStatus
	if expectedStatus <= 0 {
		expectedStatus = http.StatusOK
	}

	res := domain.HTTPProbeResult{
		Name:   fmt.Sprintf("r%d:%s", round, spec.Name),
		Method: method,
		URL:    targetURL,
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
	if err != nil {
		res.Error = fmt.Sprintf("build request: %v", err)
		return res
	}

	start := time.Now()
	resp, err := client.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = fmt.Sprintf("http request error: %v", err)
		return res
	}
	defer resp.Body.Close()

	res.StatusCode = resp.StatusCode
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	bodyText := string(bodyBytes)

	if resp.StatusCode != expectedStatus {
		res.Error = fmt.Sprintf("expected status %d, got %d", expectedStatus, resp.StatusCode)
		return res
	}
	if spec.MaxLatencyMS > 0 && res.LatencyMS > spec.MaxLatencyMS {
		res.Error = fmt.Sprintf("latency %dms exceeded ceiling %dms", res.LatencyMS, spec.MaxLatencyMS)
		return res
	}
	for _, needle := range spec.MustContain {
		if !strings.Contains(bodyText, needle) {
			res.Error = fmt.Sprintf("response body missing required substring %q", needle)
			return res
		}
	}

	res.Passed = true
	return res
}
