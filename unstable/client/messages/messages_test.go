package messages

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// F1 snapshot for isolated checkouts predating the inventory commit.
// The composed CLI checks the complete inventory including private titles.
const inventory = `
USAGE.no_args HELP.top_level USAGE.unknown_command
NOT_YOURS.no_table_view NOT_YOURS.no_table_rule NOT_YOURS.no_table_play
USAGE.operator_no_args USAGE.play_no_args INTERNAL.table_stopped
NOT_YOURS.wrong_directory NOT_YOURS.wrong_match_or_seat NOT_YOURS.no_table_view_human
RULES_PINNED.rule_missing_ledger WAIT.play_waiting TERMINAL.play_game_over
NOT_YOURS.conflicting_endpoint NOT_YOURS.bad_env_endpoint NOT_YOURS.operator_in_seat_shell
NOT_YOURS.no_table_doctor NOT_YOURS.no_table_pilot NOT_YOURS.pilot_on_principal
NOT_YOURS.no_table_turn NOT_YOURS.turn_on_principal NOT_YOURS.wrong_basis_name
NOT_YOURS.new_denied_on_operator_grant NOT_YOURS.channel_not_member NOT_YOURS.takeover_or_revoked
USAGE.view_missing_flags USAGE.shortcut_with_human USAGE.json_stdin_multiline
USAGE.bad_grep_regex USAGE.table_bad_op USAGE.serve_replay_bad_arg
USAGE.operator_invalid_config USAGE.turn_bad_arg USAGE.pilot_no_args
MISSING_COMMAND_ID.commit_or_new UNKNOWN_REF.rule_not_found UNKNOWN_REF.rule_ambiguous
UNKNOWN_REF.why_event_missing UNKNOWN_REF.why_ref_missing UNSUPPORTED.unknown_game
UNSUPPORTED.rule_unknown_game UNSUPPORTED.doctor_unknown_game BAD_CURSOR.expand
STALE_BASIS.commit_after_turn_moved ID_REUSE.table_or_commit UNDO_FLOOR.rev_zero
EXISTS.match_exists LEASE_HELD.principal_active ORDER_BLOCKED.send_quota_or_order
CONFIRM_REQUIRED.boundary_or_policy OUTCOME_UNKNOWN.lost_write_reply STORE_FAULT.storage_unavailable
PROVIDER_FAULT.provider_error NO_RULES.turn_alias NO_OPTION.turn_missing_number
SHOW_REQUIRED.turn_session OPTION_TOO_LARGE.turn_options STATE_UNREADABLE.turn_memory
TERMINAL.turn_game_over WAIT.turn_no_decision PILOT.limit_confirmed
PILOT.terminal PILOT.uncertified_or_waiting WAIT.view_waiting_on_other
WAIT.timeout EMPTY.log_page EMPTY.rule_grep
TERMINAL.view_game_over OPERATOR.unknown_command PLAY.invalid_choice_input
INVALID_CONFIG.demo ILLEGAL_PREFIX.demo ILLEGAL_ACTION.demo
`

func TestInventory(t *testing.T) {
	check := func(key string) {
		if _, ok := english[key]; !ok {
			t.Errorf("missing situation %s", key)
		}
	}
	for _, key := range strings.Fields(inventory) {
		check(key)
	}
	for _, key := range situations {
		check(key)
	}
	for key := range read("en.json") {
		if _, ok := chinese[key]; !ok {
			t.Errorf("missing Chinese situation %s", key)
		}
	}
	for key := range chinese {
		check(key)
	}
}

func TestScreenTranslations(t *testing.T) {
	if len(screenEN) != len(screenZH) || len(screenEN) == 0 {
		t.Fatal("screen catalogues differ in size")
	}
	formats := regexp.MustCompile(`%[a-z]`)
	slot := regexp.MustCompile(`\{[a-z_]+\}`)
	for key, en := range screenEN {
		zh := screenZH[key]
		if strings.TrimSpace(zh) == "" || Line("zh", key) != zh || Line("en", key) != en {
			t.Errorf("missing translation for %s", key)
		}
		if !slices.Equal(formats.FindAllString(en, -1), formats.FindAllString(zh, -1)) {
			t.Errorf("%s format parameters", key)
		}
		a, b := slot.FindAllString(en, -1), slot.FindAllString(zh, -1)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("%s placeholders %v and %v", key, a, b)
		}
	}
}
