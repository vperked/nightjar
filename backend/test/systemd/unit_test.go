package systemd_test

import (
	"strings"
	"testing"

	"nightjar/internal/systemd"
)

func TestTheUnitRunsAsRootWithoutNamingIt(t *testing.T) {
	unit := systemd.UnitContent("/opt/nightjar/nightjar", "/opt/nightjar", "root", "")
	if strings.Contains(unit, "User=") || strings.Contains(unit, "Group=") {
		t.Fatalf("root is named:\n%s", unit)
	}
	for _, want := range []string{"NoNewPrivileges=true", "ProtectControlGroups=true", "RestrictSUIDSGID=true", "ExecStart=/opt/nightjar/nightjar", "WorkingDirectory=/opt/nightjar"} {
		if !strings.Contains(unit, want) {
			t.Errorf("the unit misses %q", want)
		}
	}
	if other := systemd.UnitContent("/opt/nightjar/nightjar", "/opt/nightjar", "nightjar", ""); !strings.Contains(other, "User=nightjar\nGroup=nightjar\n") {
		t.Fatalf("another user is named:\n%s", other)
	}
}

func TestAUnitForAnotherUserCanStillUseSudo(t *testing.T) {
	unit := systemd.UnitContent("/opt/nightjar/nightjar", "/opt/nightjar", "nightjar", "")
	for _, gone := range []string{"NoNewPrivileges", "RestrictSUIDSGID"} {
		if strings.Contains(unit, gone) {
			t.Errorf("the unit keeps %s, which stops sudo:\n%s", gone, unit)
		}
	}
	if !strings.Contains(unit, "ProtectControlGroups=true") || !strings.Contains(unit, "[Install]") {
		t.Fatalf("the rest of the unit is missing:\n%s", unit)
	}
}

func TestTheUnitLeavesKernelModulesVisibleToApt(t *testing.T) {
	for _, user := range []string{"root", "nightjar"} {
		if unit := systemd.UnitContent("/opt/nightjar/nightjar", "/opt/nightjar", user, ""); strings.Contains(unit, "ProtectKernelModules") {
			t.Errorf("the unit for %s hides kernel modules:\n%s", user, unit)
		}
	}
}

func TestTheUnitGivesStoppingTimeToSave(t *testing.T) {
	unit := systemd.UnitContent("/opt/nightjar/nightjar", "/opt/nightjar", "root", "")
	if !strings.Contains(unit, "TimeoutStopSec=90\n") {
		t.Fatalf("the unit's stop timeout is too short:\n%s", unit)
	}
}
