package host

// Accept only the creating user's full-access entry. A previous trial may
// already have inherited this same single entry from its private parent.
func ownerOnlySlotACL(acl, sid string, dir bool) bool {
	if sid == "" {
		return false
	}
	prefix := "O:" + sid + "D:"
	flags := ""
	if dir {
		flags = "OICI"
	}
	end := ";FA;;;" + sid + ")"
	return acl == prefix+"P(A;"+flags+end || acl == prefix+"AI(A;"+flags+"ID"+end || acl == prefix+"(A;"+flags+"ID"+end
}
