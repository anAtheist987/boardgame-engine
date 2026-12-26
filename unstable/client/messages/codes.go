package messages

// Default situation for each code from F1. Multiple games share the wire
// fallback. More specific client observations take precedence.
var situations = map[string]string{
	"BAD_CURSOR":         "BAD_CURSOR.expand",
	"CONFIRM_REQUIRED":   "CONFIRM_REQUIRED.boundary_or_policy",
	"EXISTS":             "EXISTS.match_exists",
	"ID_REUSE":           "ID_REUSE.table_or_commit",
	"ILLEGAL_ACTION":     "ILLEGAL_ACTION.demo",
	"ILLEGAL_PREFIX":     "ILLEGAL_PREFIX.demo",
	"INTERNAL":           "INTERNAL",
	"INVALID_CONFIG":     "INVALID_CONFIG.demo",
	"LEASE_HELD":         "LEASE_HELD.principal_active",
	"MISSING_COMMAND_ID": "MISSING_COMMAND_ID.commit_or_new",
	"NOT_YOURS":          "NOT_YOURS",
	"NO_OPTION":          "NO_OPTION.turn_missing_number",
	"NO_RULES":           "NO_RULES.turn_alias",
	"OPTION_TOO_LARGE":   "OPTION_TOO_LARGE.turn_options",
	"ORDER_BLOCKED":      "ORDER_BLOCKED.send_quota_or_order",
	"OUTCOME_UNKNOWN":    "OUTCOME_UNKNOWN.lost_write_reply",
	"PROVIDER_FAULT":     "PROVIDER_FAULT.provider_error",
	"RULES_PINNED":       "RULES_PINNED",
	"SHOW_REQUIRED":      "SHOW_REQUIRED.turn_session",
	"STALE_BASIS":        "STALE_BASIS.commit_after_turn_moved",
	"STATE_UNREADABLE":   "STATE_UNREADABLE.turn_memory",
	"STORE_FAULT":        "STORE_FAULT.storage_unavailable",
	"UNDO_FLOOR":         "UNDO_FLOOR.rev_zero",
	"UNKNOWN_REF":        "UNKNOWN_REF",
	"UNSUPPORTED":        "UNSUPPORTED",
	"USAGE":              "USAGE",
}
