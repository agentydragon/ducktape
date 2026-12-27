package migrations

import "github.com/agentydragon/ducktape/agentplane/postgres/background"

// Background holds the Sampler database's background migrations. Every serving replica runs them.
var Background = background.Set{
	Table: "central_sampler_background_migration",
	Migrations: []background.Migration{
		background.New("response_summary_events", responseSummaryEvents(64)),
		background.New("response_summary_blocks", responseSummaryBlocks(8)),
		background.New("response_summary_intents", responseSummaryIntents(64)),
		background.New(placementUIDsName, placementUIDs(32)),
		background.New(executorUIDsName, executorUIDs(16)),
	},
}
