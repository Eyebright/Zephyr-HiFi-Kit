package update

import "hifihub/server/internal/domain"

// VersionCheckReport is the version-iteration summary the console renders as the
// maintenance section's health card. Every half already has its own endpoint for
// the panels that act on it (about-section self-update, packages-section fleet);
// this report exists so the maintenance page can answer "is anything behind, and
// where does it need attention" with one read instead of four guesses about
// whether the update service is wired at all.
type VersionCheckReport struct {
	// Server mirrors the self-update state machine (idle|checking|applying|
	// restarting|offline|failed) exactly as /update/status reports it.
	Server domain.ServerUpdateState `json:"server"`
	// Manifest names the release source and whether the document verified, so an
	// offline channel reads as a checked gap rather than a missing feature.
	Manifest ManifestStatus `json:"manifest"`
	// Fleet is the dry convergence snapshot: counts plus per-node stage rows.
	// Like GET /update/fleet this persists the derived rows it computes; it
	// never issues upgrade commands.
	Fleet FleetReport `json:"fleet"`
	// Android condenses the two APK facts a terminal cannot drive by itself: the
	// version the followed channel publishes and the version this server has
	// actually copied into /dl/, plus how many Android nodes sit waiting on the
	// user-confirmed prompt.
	Android AndroidVersionInfo `json:"android"`
}

type AndroidVersionInfo struct {
	Channel    string `json:"channel,omitempty"`
	Published  string `json:"published,omitempty"`
	AheadNodes int    `json:"ahead_nodes,omitempty"`
}

// VersionCheck reads the four version sources without polling the feed: the
// "check now" button stays on POST /update/check so the console has exactly one
// path that may touch the network.
func (s *Service) VersionCheck() VersionCheckReport {
	fleet := s.FleetStatus()
	published, publishedOK := s.publishedAndroidVersion()
	if !publishedOK {
		published = ""
	}
	ahead := 0
	for _, n := range fleet.Nodes {
		if n.State == "await_confirm" {
			ahead++
		}
	}
	return VersionCheckReport{
		Server:   s.ServerStatus(),
		Manifest: s.ManifestStatus(),
		Fleet:    fleet,
		Android:  AndroidVersionInfo{Channel: fleet.AndroidChannel, Published: published, AheadNodes: ahead},
	}
}
