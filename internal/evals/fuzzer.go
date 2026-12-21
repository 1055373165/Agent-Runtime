package evals

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type HTTPFuzzConfig struct {
	BaseURL        string
	Routes         []string
	Seed           int64
	Iterations     int
	Concurrency    int
	RequestTimeout time.Duration
	HTTPClient     *http.Client
}

type fuzzCase struct {
	iteration int
	method    string
	route     string
	query     string
	body      string
	contentTy string
}

func RunHTTPFuzz(ctx context.Context, cfg HTTPFuzzConfig) (domain.FuzzReport, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return domain.FuzzReport{}, errors.New("fuzz base URL is required")
	}
	iterations := cfg.Iterations
	if iterations <= 0 {
		iterations = 40
	}
	concurrency := cfg.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = time.Now().UTC().UnixNano()
	}
	routes := cfg.Routes
	if len(routes) == 0 {
		routes = []string{"/"}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}

	cases := generateFuzzCases(seed, iterations, routes)
	started := time.Now()

	var mu sync.Mutex
	var findings []domain.FuzzFinding

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	for _, fc := range cases {
		wg.Add(1)
		go func(c fuzzCase) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			finding, crashed := executeFuzzCase(ctx, client, baseURL, c)
			if crashed {
				mu.Lock()
				findings = append(findings, finding)
				mu.Unlock()
			}
		}(fc)
	}
	wg.Wait()

	sort.Slice(findings, func(i, j int) bool {
		return findings[i].Iteration < findings[j].Iteration
	})

	return domain.FuzzReport{
		Mode:       "http-release-fuzz",
		Seed:       seed,
		Iterations: iterations,
		Passed:     len(findings) == 0,
		Findings:   findings,
		DurationMS: time.Since(started).Milliseconds(),
		ExecutedAt: started.UTC(),
	}, nil
}

func RunGoFuzz(
	ctx context.Context,
	runner *sandbox.Runner,
	pkgPattern string,
	fuzzPattern string,
	fuzzTime time.Duration,
) (domain.FuzzReport, error) {
	if runner == nil {
		return domain.FuzzReport{}, errors.New("sandbox runner is required for go fuzz")
	}
	if strings.TrimSpace(pkgPattern) == "" {
		pkgPattern = "./..."
	}
	if strings.TrimSpace(fuzzPattern) == "" {
		fuzzPattern = "Fuzz"
	}
	if fuzzTime <= 0 {
		fuzzTime = 10 * time.Second
	}

	started := time.Now()
	cmd := fmt.Sprintf("go test -fuzz=%s -fuzztime=%s %s", fuzzPattern, fuzzTime.String(), pkgPattern)
	res, err := runner.RunShell(ctx, cmd, fuzzTime+60*time.Second, false)

	report := domain.FuzzReport{
		Mode:       "go-native-fuzz",
		Iterations: 1,
		Passed:     err == nil && res.ExitCode == 0 && !res.TimedOut,
		DurationMS: time.Since(started).Milliseconds(),
		ExecutedAt: started.UTC(),
	}

	if !report.Passed {
		detail := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if err != nil {
			detail = fmt.Sprintf("%v\n%s", err, detail)
		}
		if len(detail) > 1500 {
			detail = detail[len(detail)-1500:]
		}
		report.Findings = []domain.FuzzFinding{
			{
				Iteration: 1,
				Target:    pkgPattern,
				Input:     fuzzPattern,
				Failure:   detail,
				Repro:     cmd,
			},
		}
	}
	return report, nil
}

func generateFuzzCases(seed int64, iterations int, routes []string) []fuzzCase {
	rng := rand.New(rand.NewSource(seed))
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch}
	queries := []string{
		"",
		"q=../../etc/passwd",
		"limit=-1&offset=999999999999",
		"filter=" + url.QueryEscape("a\x00b🚀"),
		"id=NaN",
	}
	payloads := []string{
		"",
		"{",
		`{"id":-1,"count":9223372036854775807}`,
		`{"nested":` + strings.Repeat("[", 64) + strings.Repeat("]", 64) + `}`,
		`null`,
		`"unterminated`,
		strings.Repeat("A", 16384),
		`{"text":"hello\u0000world\n\r\t🚀"}`,
	}
	contentTypes := []string{"application/json", "text/plain", "application/octet-stream"}

	cases := make([]fuzzCase, 0, iterations)
	for i := 1; i <= iterations; i++ {
		route := routes[(i-1)%len(routes)]
		if i > len(payloads) {
			route = routes[rng.Intn(len(routes))]
		}
		if !strings.HasPrefix(route, "/") {
			route = "/" + route
		}
		if i <= len(payloads) {
			cases = append(cases, fuzzCase{
				iteration: i,
				method:    http.MethodPost,
				route:     route,
				query:     queries[(i-1)%len(queries)],
				body:      payloads[i-1],
				contentTy: "application/json",
			})
			continue
		}
		method := methods[rng.Intn(len(methods))]
		query := queries[rng.Intn(len(queries))]
		body := ""
		ct := ""
		if method != http.MethodGet && method != http.MethodDelete {
			body = payloads[rng.Intn(len(payloads))]
			ct = contentTypes[rng.Intn(len(contentTypes))]
		}
		cases = append(cases, fuzzCase{
			iteration: i,
			method:    method,
			route:     route,
			query:     query,
			body:      body,
			contentTy: ct,
		})
	}
	return cases
}

func executeFuzzCase(ctx context.Context, client *http.Client, baseURL string, fc fuzzCase) (domain.FuzzFinding, bool) {
	target := baseURL + fc.route
	if fc.query != "" {
		target += "?" + fc.query
	}

	req, err := http.NewRequestWithContext(ctx, fc.method, target, bytes.NewBufferString(fc.body))
	if err != nil {
		return domain.FuzzFinding{
			Iteration: fc.iteration,
			Target:    target,
			Method:    fc.method,
			Input:     truncateSample(fc.body, 200),
			Failure:   fmt.Sprintf("request build error: %v", err),
		}, true
	}
	if fc.contentTy != "" {
		req.Header.Set("Content-Type", fc.contentTy)
	}

	resp, err := client.Do(req)
	if err != nil {
		return domain.FuzzFinding{
			Iteration: fc.iteration,
			Target:    target,
			Method:    fc.method,
			Input:     truncateSample(fc.body, 200),
			Failure:   fmt.Sprintf("transport failure (possible server crash): %v", err),
			Repro:     buildCurlRepro(fc.method, target, fc.contentTy, fc.body),
		}, true
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 500 {
		return domain.FuzzFinding{
			Iteration:  fc.iteration,
			Target:     target,
			Method:     fc.method,
			Input:      truncateSample(fc.body, 200),
			StatusCode: resp.StatusCode,
			Failure:    fmt.Sprintf("server returned HTTP %d: %s", resp.StatusCode, truncateSample(string(bodyBytes), 300)),
			Repro:      buildCurlRepro(fc.method, target, fc.contentTy, fc.body),
		}, true
	}
	return domain.FuzzFinding{}, false
}

func buildCurlRepro(method string, target string, contentType string, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "curl -i -X %s '%s'", method, target)
	if contentType != "" {
		fmt.Fprintf(&b, " -H 'Content-Type: %s'", contentType)
	}
	if body != "" {
		escaped := strings.ReplaceAll(truncateSample(body, 200), "'", `'\''`)
		fmt.Fprintf(&b, " --data '%s'", escaped)
	}
	return b.String()
}

func truncateSample(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "...(truncated)"
}
