// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package prometheus

import (
	"sort"
	"strings"
)

func metricKey(pm *PrometheusMetric, includeName bool) string {
	const namePrefix = "metricName="
	keys := make([]string, 0, len(pm.tags))
	size := 0
	for k, v := range pm.tags {
		keys = append(keys, k)
		size += len(k) + len(v) + 2 // '=' and ','
	}
	if includeName {
		size += len(namePrefix) + len(pm.metricName) + 1
	}
	sort.Strings(keys)

	var b strings.Builder
	b.Grow(size)
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(pm.tags[k])
		b.WriteByte(',')
	}
	if includeName {
		b.WriteString(namePrefix)
		b.WriteString(pm.metricName)
		b.WriteByte(',')
	}
	return b.String()
}

// Metrics with the same tags are merged regardless of name.
func getMetricKeyForMerging(pm *PrometheusMetric) string {
	return metricKey(pm, false)
}

// Delta calculation assumes a metric name and tag set identify a single metric type.
func getUniqMetricKey(pm *PrometheusMetric) string {
	return metricKey(pm, true)
}

func mergeMetrics(pmb PrometheusMetricBatch) (result []*metricMaterial) {
	metricMap := make(map[string]*metricMaterial)
	for _, pm := range pmb {
		metricKey := getMetricKeyForMerging(pm)
		metricData := metricMap[metricKey]
		metricMap[metricKey] = mergePrometheusMetrics(metricData, pm)
	}
	for _, mm := range metricMap {
		result = append(result, mm)
	}
	return result
}

// return a metricMaterial merged with prometheusMetrics
func mergePrometheusMetrics(mm *metricMaterial, pm *PrometheusMetric) *metricMaterial {
	if mm == nil {
		// metricType is not propagated to metricMaterial intentionally.
		mm = &metricMaterial{tags: pm.tags, fields: map[string]interface{}{}, timeInMS: pm.timeInMS}
	}

	mm.fields[pm.metricName] = pm.metricValue
	return mm
}

func isInternalMetric(metricName string) bool {
	//For each endpoint, Prometheus produces a set of internal metrics. See https://prometheus.io/docs/concepts/jobs_instances/
	return metricName == "up" || strings.HasPrefix(metricName, "scrape_")
}
