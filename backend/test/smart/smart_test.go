package smart_test

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"nightjar/internal/smart"
)

const hdd = `{"smartctl":{"exit_status":0},"model_name":"WDC WD80EFAX","serial_number":"S1","user_capacity":{"bytes":8001563222016},"rotation_rate":5400,
"smart_status":{"passed":true},"temperature":{"current":41},"power_on_time":{"hours":30000},
"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","raw":{"value":8}},{"id":197,"name":"Current_Pending_Sector","raw":{"value":0}},{"id":199,"name":"UDMA_CRC_Error_Count","raw":{"value":0}}]}}`

const nvme = `{"smartctl":{"exit_status":0},"model_name":"WDC PC SN530","serial_number":"N1","user_capacity":{"bytes":512110190592},
"smart_status":{"passed":true},"temperature":{"current":54},"power_on_time":{"hours":19633},
"nvme_smart_health_information_log":{"critical_warning":0,"available_spare":100,"available_spare_threshold":10,"percentage_used":220,"data_units_written":2772796635,"media_errors":0,"unsafe_shutdowns":330}}`

const asleep = `{"smartctl":{"exit_status":2,"messages":[{"string":"Device is in STANDBY mode, exit(2)","severity":"information"}]}}`

type fake struct{ sda, nvme string }

func (f *fake) run(_ context.Context, args ...string) ([]byte, error) {
	switch args[len(args)-1] {
	case "--json":
		return []byte(`{"devices":[{"name":"/dev/sda","type":"sat"},{"name":"/dev/nvme0","type":"nvme"}]}`), nil
	case "/dev/sda":
		return []byte(f.sda), nil
	case "/dev/nvme0":
		return []byte(f.nvme), nil
	}
	return nil, errors.New("unexpected " + strings.Join(args, " "))
}

var limits = smart.Limits{HDD: 55, SSD: 70}

func TestReadsAndAssessesDrives(t *testing.T) {
	f := &fake{sda: hdd, nvme: nvme}
	r := smart.NewReader()
	r.Run = f.run
	drives, err := r.Read(context.Background(), time.Now(), limits)
	if err != nil || len(drives) != 2 {
		t.Fatalf("%v %v", drives, err)
	}
	sda, nv := drives[0], drives[1]
	if !sda.Rotational || *sda.Reallocated != 8 || sda.Health != "warning" || sda.Problems[0] != "8 reallocated sectors" {
		t.Fatalf("hdd: %+v", sda)
	}
	if nv.Rotational || *nv.PercentUsed != 220 || nv.Health != "good" || len(nv.Problems) != 0 {
		t.Fatalf("nvme: %+v", nv)
	}
	if len(nv.Notes) != 1 || !strings.Contains(nv.Notes[0], "220% of its rated endurance, by the drive's own estimate") {
		t.Fatalf("nvme notes: %q", nv.Notes)
	}
	if nv.BytesWritten == nil || *nv.BytesWritten != 2772796635*512000 {
		t.Fatalf("bytes written: %v", nv.BytesWritten)
	}
}

func TestWearPastItsRating(t *testing.T) {
	yes := true
	i := func(v int) *int { return &v }
	n := func(v int64) *int64 { return &v }
	cases := []struct {
		name   string
		d      smart.Drive
		health string
		say    string
	}{
		{"within its rating", smart.Drive{Passed: &yes, CriticalWarning: i(0), PercentUsed: i(60), AvailableSpare: i(100), SpareThreshold: i(10), MediaErrors: n(0)}, "good", ""},
		{"past it, all spare left", smart.Drive{Passed: &yes, CriticalWarning: i(0), PercentUsed: i(220), AvailableSpare: i(100), SpareThreshold: i(10), MediaErrors: n(0)}, "good", ""},
		{"past it, spare falling", smart.Drive{Passed: &yes, CriticalWarning: i(0), PercentUsed: i(220), AvailableSpare: i(94), SpareThreshold: i(10), MediaErrors: n(0)}, "warning", "spare capacity is down to 94%"},
		{"past it, media errors", smart.Drive{Passed: &yes, CriticalWarning: i(0), PercentUsed: i(150), AvailableSpare: i(100), SpareThreshold: i(10), MediaErrors: n(3)}, "warning", "media errors: plan to replace it"},
	}
	for _, c := range cases {
		smart.Assess(&c.d, limits)
		if c.d.Health != c.health {
			t.Errorf("%s: %s %q", c.name, c.d.Health, c.d.Problems)
		}
		if got := smart.WearWarning(c.d); (c.say == "") != (got == "") || !strings.Contains(got, c.say) {
			t.Errorf("%s: %q", c.name, got)
		}
		if c.say != "" && !slices.Contains(c.d.Problems, smart.WearWarning(c.d)) {
			t.Errorf("%s: the warning is among its problems: %q", c.name, c.d.Problems)
		}
		if past := *c.d.PercentUsed >= 100; past != (len(c.d.Notes)+len(c.d.Problems) > 0) || (c.say != "" && len(c.d.Notes) > 0) {
			t.Errorf("%s: notes %q, problems %q", c.name, c.d.Notes, c.d.Problems)
		}
	}
}

func TestSleepingDiskKeepsItsLastReading(t *testing.T) {
	f := &fake{sda: hdd, nvme: nvme}
	r := smart.NewReader()
	r.Run = f.run
	r.Read(context.Background(), time.Unix(1000, 0), limits)
	f.sda = asleep
	drives, _ := r.Read(context.Background(), time.Unix(2000, 0), limits)
	if sda := drives[0]; !sda.Asleep || sda.Model != "WDC WD80EFAX" || sda.Checked != 1000 {
		t.Fatalf("asleep: %+v", sda)
	}

	fresh := smart.NewReader()
	fresh.Run = f.run
	fresh.Restore(drives)
	got, _ := fresh.Read(context.Background(), time.Unix(3000, 0), limits)
	if got[0].Model != "WDC WD80EFAX" || !got[0].Asleep {
		t.Fatalf("restored: %+v", got[0])
	}
}

func TestAssessVerdicts(t *testing.T) {
	yes, no := true, false
	i := func(v int) *int { return &v }
	cases := []struct {
		name string
		d    smart.Drive
		want string
	}{
		{"healthy", smart.Drive{Passed: &yes, Temperature: i(40)}, "good"},
		{"failed self-assessment", smart.Drive{Passed: &no}, "failing"},
		{"failing attribute", smart.Drive{Passed: &yes, FailingAttributes: []string{"Reallocated_Sector_Ct"}}, "failing"},
		{"read-only nvme", smart.Drive{Passed: &yes, CriticalWarning: i(0x08)}, "failing"},
		{"hot nvme is a warning, not a failure", smart.Drive{Passed: &yes, CriticalWarning: i(0x02)}, "warning"},
		{"hot hard disk", smart.Drive{Passed: &yes, Rotational: true, Temperature: i(58)}, "warning"},
		{"warm ssd is fine", smart.Drive{Passed: &yes, Temperature: i(58)}, "good"},
		{"low spare", smart.Drive{Passed: &yes, AvailableSpare: i(15), SpareThreshold: i(10)}, "warning"},
		{"no data", smart.Drive{}, "unknown"},
	}
	for _, c := range cases {
		smart.Assess(&c.d, limits)
		if c.d.Health != c.want {
			t.Errorf("%s: %s %v", c.name, c.d.Health, c.d.Problems)
		}
	}
}

func TestMissingSmartctl(t *testing.T) {
	r := smart.NewReader()
	r.Run = func(context.Context, ...string) ([]byte, error) { return nil, exec.ErrNotFound }
	if _, err := r.Read(context.Background(), time.Now(), limits); !errors.Is(err, smart.ErrNoSmartctl) {
		t.Fatalf("%v", err)
	}
	if _, problem := r.Drives(); !strings.Contains(problem, "apt install smartmontools") {
		t.Fatalf("the reason is kept for the dashboard: %q", problem)
	}
}

func TestADriveThatStopsAnsweringIsNotAsleep(t *testing.T) {
	f := &fake{sda: hdd, nvme: nvme}
	r := smart.NewReader()
	r.Run = f.run
	r.Read(context.Background(), time.Unix(1000, 0), limits)
	// Exit bit 2 is also "device open failed"; only a standby message means asleep.
	f.sda = `{"smartctl":{"exit_status":2,"messages":[{"string":"Smartctl open device: /dev/sda [SAT] failed: No such device","severity":"error"}]}}`
	drives, _ := r.Read(context.Background(), time.Unix(2000, 0), limits)
	sda := drives[0]
	if sda.Asleep || !strings.Contains(sda.Error, "open device") || sda.Health == "good" {
		t.Fatalf("an unreadable drive must show as such: %+v", sda)
	}
	if sda.Model != "WDC WD80EFAX" || sda.Serial != "S1" || sda.Checked != 1000 {
		t.Fatalf("it keeps its identity and its last check time: %+v", sda)
	}
}

func TestDrivesBehindARaidControllerAreKeptApart(t *testing.T) {
	r := smart.NewReader()
	r.Run = func(_ context.Context, args ...string) ([]byte, error) {
		if args[len(args)-1] == "--json" {
			return []byte(`{"devices":[{"name":"/dev/bus/0","type":"megaraid,0"},{"name":"/dev/bus/0","type":"megaraid,1"}]}`), nil
		}
		serial := map[string]string{"--device=megaraid,0": "A", "--device=megaraid,1": "B"}[args[len(args)-2]]
		return []byte(`{"smartctl":{"exit_status":0},"model_name":"HGST","serial_number":"` + serial + `","smart_status":{"passed":true}}`), nil
	}
	r.Read(context.Background(), time.Now(), limits)
	drives, _ := r.Drives()
	if len(drives) != 2 || drives[0].Serial != "A" || drives[1].Serial != "B" {
		t.Fatalf("got %+v", drives)
	}
}

// A drive the scan stops finding is kept with its last reading and marked missing, not dropped; found
// again, it is not. One found under a new device name after a reboot is not missing; one removed for
// good is forgotten after a week.
func TestADriveThatDisappearsIsMarkedMissing(t *testing.T) {
	scan := `{"devices":[{"name":"/dev/sda","type":"sat"},{"name":"/dev/nvme0","type":"nvme"}]}`
	f := &fake{sda: hdd, nvme: nvme}
	r := smart.NewReader()
	r.Run = func(ctx context.Context, args ...string) ([]byte, error) {
		if args[len(args)-1] == "--json" {
			return []byte(scan), nil
		}
		return f.run(ctx, args...)
	}
	r.Read(context.Background(), time.Unix(1000, 0), limits)
	scan = `{"devices":[{"name":"/dev/nvme0","type":"nvme"}]}`
	drives, err := r.Read(context.Background(), time.Unix(2000, 0), limits)
	if err != nil || len(drives) != 2 {
		t.Fatalf("%+v %v", drives, err)
	}
	sda := drives[1]
	if sda.Device != "/dev/sda" || sda.Missing != 2000 || !strings.Contains(sda.Error, "no longer found") || sda.Health != "warning" || sda.Checked != 1000 || sda.Model != "WDC WD80EFAX" {
		t.Fatalf("missing: %+v", sda)
	}
	drives, _ = r.Read(context.Background(), time.Unix(3000, 0), limits)
	if len(drives) != 2 || drives[1].Missing != 2000 {
		t.Fatalf("still missing: %+v", drives)
	}
	scan = `{"devices":[{"name":"/dev/sda","type":"sat"},{"name":"/dev/nvme0","type":"nvme"}]}`
	drives, _ = r.Read(context.Background(), time.Unix(4000, 0), limits)
	if len(drives) != 2 || drives[0].Missing != 0 || drives[0].Error != "" || drives[0].Checked != 4000 {
		t.Fatalf("back: %+v", drives)
	}

	fresh := smart.NewReader()
	fresh.Restore([]smart.Drive{{Device: "/dev/sdb", Type: "sat", Serial: "S1"}, {Device: "/dev/sdc", Type: "sat", Serial: "S9", Checked: 100}})
	fresh.Run = r.Run
	drives, _ = fresh.Read(context.Background(), time.Unix(5000, 0), limits)
	if len(drives) != 3 || drives[2].Device != "/dev/sdc" || drives[2].Missing != 5000 {
		t.Fatalf("after a restart: %+v", drives)
	}
	drives, _ = fresh.Read(context.Background(), time.Unix(5000+8*24*3600, 0), limits)
	if len(drives) != 2 {
		t.Fatalf("not forgotten: %+v", drives)
	}
}
