package render_test

import (
	"os"

	"github.com/grafana/alloy-operator/internal/charts"
)

func writeEmbedded(s *charts.Store, version, dst string) error {
	data, err := s.Tarball(version)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}
