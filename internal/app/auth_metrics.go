package app

import "github.com/tociva/billmesh/internal/auth"

func (m *paymentMetrics) delegationAuthObservation(observation auth.DelegationVerifierObservation) {
	if m == nil {
		return
	}
	switch observation.Stage {
	case "verification":
		m.observe("billmesh_auth_verification_duration_seconds", metricLabels{
			"verifier":   "delegation",
			"key_source": boundedMetricValue(observation.KeySource, "cache", "stale", "refresh", "none"),
			"outcome":    boundedMetricValue(observation.Outcome, "success", "failure"),
		}, observation.Duration)
	case "jwks_refresh":
		labels := metricLabels{
			"mode":    boundedMetricValue(observation.Mode, "startup", "proactive", "blocking"),
			"outcome": boundedMetricValue(observation.Outcome, "success", "failure"),
		}
		m.increment("billmesh_auth_jwks_refresh_total", labels)
		m.observe("billmesh_auth_jwks_refresh_duration_seconds", labels, observation.Duration)
	}
}
