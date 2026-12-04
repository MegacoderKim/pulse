module github.com/MegacoderKim/pulse/adapters/postgres

go 1.25.0

// Coordinated with root module release v0.5.0 (which introduces
// examples/incident-console/store and examples/incident-console/console).
// Tag root v0.5.0 and adapters/postgres/v0.5.0 together when publishing.
require (
	github.com/MegacoderKim/pulse v0.5.0
	github.com/jackc/pgx/v5 v5.13.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
)

replace github.com/MegacoderKim/pulse => ../..
