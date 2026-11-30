package checkout

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var (
	returnPlaceholderPattern = regexp.MustCompile(`^\{([a-z][a-z0-9_]{0,31})\}$`)
	returnValuePattern       = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,256}$`)
	unsafeRedirectQueryKey   = regexp.MustCompile(`(?i)^(url|uri|redirect|redirect_uri|return|return_url|next|continue|callback|destination)$`)
)

type ReturnURLRegistration struct {
	Template string
}

type compiledReturnURL struct {
	scheme      string
	host        string
	path        string
	staticQuery map[string]string
	variable    map[string]string
}

type ReturnURLPolicy struct {
	Application string
	Environment string
	fallback    string
	rules       []compiledReturnURL
}

// NewReturnURLPolicy compiles exact URLs and constrained query templates. A
// placeholder must occupy a complete query value, for example
// ?resource_id={resource_id}; paths and origins always match exactly.
func NewReturnURLPolicy(application, environment string, registrations []ReturnURLRegistration, fallback string) (*ReturnURLPolicy, error) {
	if strings.TrimSpace(application) == "" || strings.TrimSpace(environment) == "" {
		return nil, errors.New("return URL policy requires application and environment")
	}
	if len(registrations) == 0 {
		return nil, errors.New("return URL policy requires at least one registered URL")
	}
	fallbackURL, err := parseStrictReturnURL(fallback, false)
	if err != nil {
		return nil, fmt.Errorf("invalid Billmesh fallback URL: %w", err)
	}
	if fallbackURL.Hostname() != "checkout.billme.sh" && fallbackURL.Hostname() != "localhost" {
		return nil, errors.New("return URL fallback must be hosted by Billmesh checkout")
	}
	policy := &ReturnURLPolicy{Application: application, Environment: environment, fallback: fallback, rules: make([]compiledReturnURL, 0, len(registrations))}
	seen := make(map[string]struct{}, len(registrations))
	for _, registration := range registrations {
		if _, exists := seen[registration.Template]; exists {
			return nil, fmt.Errorf("duplicate registered return URL %q", registration.Template)
		}
		seen[registration.Template] = struct{}{}
		rule, err := compileReturnURL(registration.Template)
		if err != nil {
			return nil, fmt.Errorf("invalid registered return URL %q: %w", registration.Template, err)
		}
		policy.rules = append(policy.rules, rule)
	}
	return policy, nil
}

func (p *ReturnURLPolicy) ValidateCreation(successURL, cancelURL string) error {
	if p == nil {
		return errors.New("return URL policy is required")
	}
	if !p.Allows(successURL) {
		return errors.New("success URL is not registered for the application")
	}
	if !p.Allows(cancelURL) {
		return errors.New("cancel URL is not registered for the application")
	}
	return nil
}

func (p *ReturnURLPolicy) Allows(raw string) bool {
	if p == nil {
		return false
	}
	candidate, err := parseStrictReturnURL(raw, false)
	if err != nil {
		return false
	}
	query, err := uniqueQuery(candidate.RawQuery)
	if err != nil {
		return false
	}
	for _, rule := range p.rules {
		if rule.matches(candidate, query) {
			return true
		}
	}
	return false
}

type ReturnURLDecision struct {
	URL      string
	Fallback bool
}

// ResolveBeforeRedirect revalidates the snapshotted destination against the
// application's current registration. Removed destinations fail closed to the
// Billmesh-owned fallback page.
func (p *ReturnURLPolicy) ResolveBeforeRedirect(snapshotted string) ReturnURLDecision {
	if p != nil && p.Allows(snapshotted) {
		return ReturnURLDecision{URL: snapshotted}
	}
	if p == nil {
		return ReturnURLDecision{}
	}
	return ReturnURLDecision{URL: p.fallback, Fallback: true}
}

func compileReturnURL(raw string) (compiledReturnURL, error) {
	parsed, err := parseStrictReturnURL(raw, true)
	if err != nil {
		return compiledReturnURL{}, err
	}
	query, err := uniqueQuery(parsed.RawQuery)
	if err != nil {
		return compiledReturnURL{}, err
	}
	rule := compiledReturnURL{
		scheme: parsed.Scheme, host: parsed.Host, path: parsed.EscapedPath(),
		staticQuery: make(map[string]string), variable: make(map[string]string),
	}
	for key, value := range query {
		if unsafeRedirectQueryKey.MatchString(key) {
			return compiledReturnURL{}, fmt.Errorf("query key %q can create an open redirect chain", key)
		}
		match := returnPlaceholderPattern.FindStringSubmatch(value)
		if match == nil {
			if containsURLLikeValue(value) {
				return compiledReturnURL{}, fmt.Errorf("query value for %q contains a redirect target", key)
			}
			rule.staticQuery[key] = value
			continue
		}
		rule.variable[key] = match[1]
	}
	return rule, nil
}

func (r compiledReturnURL) matches(candidate *url.URL, query map[string]string) bool {
	if candidate.Scheme != r.scheme || candidate.Host != r.host || candidate.EscapedPath() != r.path {
		return false
	}
	if len(query) != len(r.staticQuery)+len(r.variable) {
		return false
	}
	for key, expected := range r.staticQuery {
		if query[key] != expected {
			return false
		}
	}
	for key := range r.variable {
		if !returnValuePattern.MatchString(query[key]) {
			return false
		}
	}
	return true
}

func parseStrictReturnURL(raw string, allowTemplate bool) (*url.URL, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.HasPrefix(raw, "//") {
		return nil, errors.New("return URL must be an absolute URL without surrounding whitespace")
	}
	if strings.ContainsAny(raw, "\\\r\n\t") {
		return nil, errors.New("return URL contains prohibited characters")
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return nil, errors.New("return URL must be absolute")
	}
	if parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return nil, errors.New("return URL cannot contain opaque data, credentials, or a fragment")
	}
	if parsed.Scheme != strings.ToLower(parsed.Scheme) || parsed.Host != strings.ToLower(parsed.Host) {
		return nil, errors.New("return URL scheme and host must be normalized lowercase")
	}
	if strings.HasSuffix(parsed.Hostname(), ".") || strings.Contains(parsed.Host, "@") {
		return nil, errors.New("return URL host is ambiguous")
	}
	if !isNormalizedASCIIHost(parsed.Hostname()) {
		return nil, errors.New("return URL host must use normalized ASCII")
	}
	if parsed.Scheme != "https" {
		if parsed.Scheme != "http" || !isLocalReturnHost(parsed.Hostname()) {
			return nil, errors.New("return URL must use HTTPS outside local development")
		}
	}
	if parsed.Path == "" || !strings.HasPrefix(parsed.Path, "/") {
		return nil, errors.New("return URL requires an absolute path")
	}
	if parsed.RawPath != "" || strings.Contains(strings.ToLower(parsed.EscapedPath()), "%2f") || strings.Contains(parsed.Path, "//") {
		return nil, errors.New("return URL path uses ambiguous encoding")
	}
	if strings.Contains(parsed.RawQuery, "%") {
		return nil, errors.New("return URL query uses ambiguous encoding")
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, errors.New("return URL path cannot contain dot segments")
		}
	}
	if !allowTemplate && (strings.Contains(raw, "{") || strings.Contains(raw, "}")) {
		return nil, errors.New("return URL cannot contain template placeholders")
	}
	return parsed, nil
}

func uniqueQuery(raw string) (map[string]string, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, errors.New("return URL query is invalid")
	}
	result := make(map[string]string, len(values))
	for key, items := range values {
		if key == "" || len(items) != 1 {
			return nil, errors.New("return URL query keys must be unique and non-empty")
		}
		result[key] = items[0]
	}
	return result, nil
}

func containsURLLikeValue(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(value, "//")
}

func isLocalReturnHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isNormalizedASCIIHost(host string) bool {
	for _, char := range host {
		if char > 127 {
			return false
		}
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || strings.HasPrefix(label, "xn--") {
			return false
		}
	}
	return true
}

// RegisteredTemplates returns stable, non-secret operator diagnostics.
func (p *ReturnURLPolicy) RegisteredTemplates() []string {
	if p == nil {
		return nil
	}
	result := make([]string, 0, len(p.rules))
	for _, rule := range p.rules {
		keys := make([]string, 0, len(rule.staticQuery)+len(rule.variable))
		for key := range rule.staticQuery {
			keys = append(keys, key+"="+rule.staticQuery[key])
		}
		for key, placeholder := range rule.variable {
			keys = append(keys, key+"={"+placeholder+"}")
		}
		sort.Strings(keys)
		value := rule.scheme + "://" + rule.host + rule.path
		if len(keys) > 0 {
			value += "?" + strings.Join(keys, "&")
		}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
