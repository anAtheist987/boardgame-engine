package wire

// Exit is the process status shared by JSON and human clients.
type Exit = int

const (
	ExitOK Exit = iota
	ExitInternal
	ExitRejected
	ExitStaleBasis
	ExitNotYours
	ExitUsage
)

type packetError string

func (e packetError) Error() string { return string(e) }

const (
	invalid   = packetError("USAGE")
	missingID = packetError("MISSING_COMMAND_ID")
)

func ErrorCode(err error) string {
	switch err {
	case nil:
		return ""
	case missingID, invalid:
		return err.Error()
	default:
		return "INTERNAL"
	}
}

func ExitCode(code string) Exit {
	if code == "" {
		return ExitOK
	}
	return protocolError(code).exit
}

func (r Response) ExitCode() Exit {
	if r.OK && r.Reject == nil && r.Data != nil {
		return ExitOK
	}
	if !r.OK && r.Reject != nil && r.Reject.Code != "" {
		return ExitCode(r.Reject.Code)
	}
	return ExitInternal
}

type rejection struct {
	code         string
	exit         Exit
	ref, message string
}

func protocolError(code string) rejection {
	for _, e := range [...]rejection{
		{"INTERNAL", ExitInternal, "internal", "Internal error."},
		{"OUTCOME_UNKNOWN", ExitInternal, "internal", "Outcome unknown. Retry the identical request."},
		{"STORE_FAULT", ExitInternal, "internal", "Storage is unavailable."},
		{"RULES_PINNED", ExitInternal, "provider", "The required rules version is unavailable."},
		{"PROVIDER_FAULT", ExitInternal, "provider", "The rules could not be applied."},
		{"ID_REUSE", ExitRejected, "idempotency", "This command ID was already used."},
		{"EXISTS", ExitRejected, "control", "This match name is unavailable."},
		{"UNDO_FLOOR", ExitRejected, "control", "Undo is unavailable at that revision."},
		{"BAD_CURSOR", ExitRejected, "cursor", "Refresh this page."},
		{"UNKNOWN_REF", ExitRejected, "index", "Unknown rule reference."},
		{"UNSUPPORTED", ExitRejected, "control", "This operation is unavailable."},
		{"LEASE_HELD", ExitRejected, "policy", "Principal control is active."},
		{"ORDER_BLOCKED", ExitRejected, "policy", "This action conflicts with an order."},
		{"CONFIRM_REQUIRED", ExitRejected, "policy", "Principal confirmation is required."},
		{"STALE_BASIS", ExitStaleBasis, "basis", "This prompt has closed."},
		{"NOT_YOURS", ExitNotYours, "auth", "Access denied."},
		{"USAGE", ExitUsage, "usage", "Invalid request."},
		{"MISSING_COMMAND_ID", ExitUsage, "usage", "A command ID is required."},
	} {
		if e.code == code {
			return e
		}
	}
	return rejection{exit: ExitRejected}
}

// Failure accepts registered protocol codes only. Game rejections require
// their own rule references and a checked, public fallback.
func Failure(code string) Response {
	e := protocolError(code)
	if e.code == "" {
		e = protocolError("INTERNAL")
	}
	return Response{V: Version, Now: Now{Yours: []ID{}, WaitingOn: []ID{}, Where: []ID{}}, Next: []string{},
		Reject: &Reject{Code: e.code, RuleRef: Refs{"BGE:wire#" + e.ref}, Message: e.message, Fix: []string{}}}
}
