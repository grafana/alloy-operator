# Embedded Alloy charts

Chart tarballs (`<version>.tgz` plus `<version>.digest`) are fetched into this directory by
`go run ./cmd/fetchcharts` and are not committed (see `operator/.gitignore`). They are embedded into the binary.
