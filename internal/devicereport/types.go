// Package devicereport defines the transport-neutral identity of a complete
// authenticated custom-device observation.
package devicereport

type Snapshot struct {
	BootID       string `json:"boot_id"`
	Generation   int64  `json:"generation"`
	Sequence     int64  `json:"sequence"`
	ObservedAtMS int64  `json:"observed_at_ms"`
}
