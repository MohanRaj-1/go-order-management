package metrics

import (
	"database/sql"

	"github.com/prometheus/client_golang/prometheus"
)

type DBStatsProvider interface {
	Stats() sql.DBStats
}

type dbStatsCollector struct {
	db DBStatsProvider
}

func newDBStatsCollector(db DBStatsProvider) *dbStatsCollector {
	return &dbStatsCollector{
		db: db,
	}
}

func (c *dbStatsCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range dbStatsDescriptors() {
		ch <- desc
	}
}

func (c *dbStatsCollector) Collect(ch chan<- prometheus.Metric) {
	stats := c.db.Stats()

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsOpenDesc,
		prometheus.GaugeValue,
		float64(stats.OpenConnections),
	)

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsInUseDesc,
		prometheus.GaugeValue,
		float64(stats.InUse),
	)

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsIdleDesc,
		prometheus.GaugeValue,
		float64(stats.Idle),
	)

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsWaitCountDesc,
		prometheus.CounterValue,
		float64(stats.WaitCount),
	)

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsWaitDurationDesc,
		prometheus.CounterValue,
		stats.WaitDuration.Seconds(),
	)

	ch <- prometheus.MustNewConstMetric(
		dbConnectionsMaxOpenDesc,
		prometheus.GaugeValue,
		float64(stats.MaxOpenConnections),
	)
}

var (
	dbConnectionsOpenDesc = prometheus.NewDesc(
		"db_connections_open",
		"Number of open database connections.",
		nil,
		nil,
	)

	dbConnectionsInUseDesc = prometheus.NewDesc(
		"db_connections_in_use",
		"Number of database connections currently in use.",
		nil,
		nil,
	)

	dbConnectionsIdleDesc = prometheus.NewDesc(
		"db_connections_idle",
		"Number of idle database connections.",
		nil,
		nil,
	)

	dbConnectionsWaitCountDesc = prometheus.NewDesc(
		"db_connections_wait_count_total",
		"Total number of waits for a database connection.",
		nil,
		nil,
	)

	dbConnectionsWaitDurationDesc = prometheus.NewDesc(
		"db_connections_wait_duration_seconds_total",
		"Total time spent waiting for database connections, in seconds.",
		nil,
		nil,
	)

	dbConnectionsMaxOpenDesc = prometheus.NewDesc(
		"db_connections_max_open",
		"Maximum number of open database connections allowed.",
		nil,
		nil,
	)
)

func dbStatsDescriptors() []*prometheus.Desc {
	return []*prometheus.Desc{
		dbConnectionsOpenDesc,
		dbConnectionsInUseDesc,
		dbConnectionsIdleDesc,
		dbConnectionsWaitCountDesc,
		dbConnectionsWaitDurationDesc,
		dbConnectionsMaxOpenDesc,
	}
}
