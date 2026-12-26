package host

import "testing"

func TestConfirmationACL(t *testing.T) {
	const owner = "S-1-5-21-1-2-3-1001"
	const other = "S-1-5-21-1-2-3-1002"
	prefix := "O:" + owner + "D:"
	private := prefix + "P(A;OICI;FA;;;" + owner + ")"
	inherited := prefix + "AI(A;ID;FA;;;" + owner + ")"
	if !ownerOnlySlotACL(private, owner, true) || !ownerOnlySlotACL(inherited, owner, false) {
		t.Fatal("refused private slot")
	}
	for _, bad := range []string{"", prefix, inherited + "(A;;FR;;;BU)", inherited + "(A;;FR;;;" + other + ")", prefix + "P(A;;FA;;;" + other + ")"} {
		if ownerOnlySlotACL(bad, owner, false) {
			t.Fatal("accepted another user's read permission")
		}
	}
}
