package caldav

import (
	"encoding/binary"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/domain"
)

func TestDecodeIDs(t *testing.T) {
	t.Parallel()
	const home = "/dav/calendars/user/"
	tests := []struct {
		name    string
		path    string
		raw     string // used instead of the encoded path if set
		wantCal string // "" means ErrNotFound for calendar IDs
		wantObj bool
	}{
		{name: "calendar", path: home + "work/", wantCal: home + "work/"},
		{name: "calendar without slash", path: home + "work", wantCal: home + "work/"},
		{name: "object", path: home + "work/a.ics", wantObj: true},
		{name: "home itself", path: home},
		{name: "outside home", path: "/dav/calendars/other/work/"},
		{name: "prefix trick", path: "/dav/calendars/user2/work/"},
		{name: "dot dot", path: home + "../other/work/"},
		{name: "dot segment", path: home + "./work/"},
		{name: "double slash", path: home + "/work/"},
		{name: "nested", path: home + "a/b/c/"},
		{name: "absolute URL", path: "https://evil.example" + home + "work/"},
		{name: "query", path: home + "work/?x"},
		{name: "backslash", path: home + "work\\..\\x/"},
		{name: "NUL", path: home + "work\x00/"},
		{name: "invalid UTF-8", path: home + "\xff/"},
		{name: "not base64", raw: "*/*"},
		{name: "empty", raw: ""},
		{name: "too long", raw: strings.Repeat("A", 5000)},
	}
	c := newTestCodec(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			id := tt.raw
			if tt.raw == "" && tt.path != "" {
				id = c.encode(tt.path)
			}
			cal, err := c.decodeCalendarID(home, id)
			if tt.wantCal != "" {
				mustNoErr(t, err)
				if cal != tt.wantCal {
					t.Fatalf("calendar = %q; want %q", cal, tt.wantCal)
				}
			} else if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("decodeCalendarID err = %v; want ErrNotFound", err)
			}
			obj, parent, err := c.decodeObjectID(home, id)
			if tt.wantObj {
				mustNoErr(t, err)
				if obj != tt.path || parent != home+"work/" {
					t.Fatalf("object = %q in %q", obj, parent)
				}
			} else if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("decodeObjectID err = %v; want ErrNotFound", err)
			}
		})
	}
}

func TestVTimezone(t *testing.T) {
	t.Parallel()
	berlin := []string{
		"BEGIN:DAYLIGHT", "DTSTART:20240331T020000", "TZOFFSETFROM:+0100", "TZOFFSETTO:+0200", "TZNAME:CEST",
		"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU",
		"BEGIN:STANDARD", "DTSTART:20241027T030000", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU",
	}
	tests := []struct {
		tz   string
		rule string // if set, the zone is known by this POSIX TZ rule only
		want []string
	}{
		{tz: "Europe/Berlin", want: berlin},
		{tz: "America/New_York", want: []string{
			"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU", "TZOFFSETTO:-0400",
		}},
		{tz: "Asia/Tokyo", want: []string{"BEGIN:STANDARD", "DTSTART:20250101T000000", "TZOFFSETFROM:+0900", "TZOFFSETTO:+0900"}},
		{tz: "Asia/Kolkata", want: []string{"TZOFFSETTO:+0530"}},
		{tz: "UTC", want: []string{"TZOFFSETTO:+0000"}},
		// Slim tzdata, such as Go's embedded copy that Windows uses, describes
		// current years by the rule alone.
		{tz: "Europe/Berlin", rule: "CET-1CEST,M3.5.0,M10.5.0/3", want: berlin},
		{tz: "Australia/Sydney", rule: "AEST-10AEDT,M10.1.0,M4.1.0/3", want: []string{
			"BEGIN:STANDARD", "DTSTART:20240407T030000", "RRULE:FREQ=YEARLY;BYMONTH=4;BYDAY=1SU", "TZOFFSETTO:+1000",
			"BEGIN:DAYLIGHT", "DTSTART:20241006T020000", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=1SU", "TZNAME:AEDT",
		}},
	}
	for _, tt := range tests {
		name := tt.tz
		if tt.rule != "" {
			name += " rule only"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			loc, err := time.LoadLocation(tt.tz)
			mustNoErr(t, err)
			if tt.rule != "" {
				loc = ruleOnlyZone(t, tt.tz, tt.rule)
			}
			cal := newCalendar()
			cal.Children = append(cal.Children, vtimezone(loc, 2025))
			var b strings.Builder
			mustNoErr(t, ical.NewEncoder(&b).Encode(cal))
			for _, w := range tt.want {
				if !strings.Contains(b.String(), w) {
					t.Errorf("VTIMEZONE lacks %q:\n%s", w, b.String())
				}
			}
		})
	}
}

func TestTransitions(t *testing.T) {
	t.Parallel()
	// UTC+1, with summer time from January 1st, 02:00 to July 1st (day 182),
	// 02:00: the first day of the year has a transition, and so has the
	// first one after it.
	loc := ruleOnlyZone(t, "Test/NewYear", "AAA-1BBB,J1/2,J182")
	got := transitions(loc, 2025)
	want := []transition{
		{at: time.Date(2025, time.January, 1, 1, 0, 0, 0, time.UTC), from: 3600, to: 7200, name: "BBB", dst: true},
		{at: time.Date(2025, time.July, 1, 0, 0, 0, 0, time.UTC), from: 7200, to: 3600, name: "AAA"},
	}
	if len(got) != len(want) {
		t.Fatalf("transitions = %v; want %v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.at.Equal(w.at) || g.from != w.from || g.to != w.to || g.name != w.name || g.dst != w.dst {
			t.Errorf("transitions[%d] = %+v; want %+v", i, g, w)
		}
	}
}

// ruleOnlyZone returns a zone without transitions, known only by the POSIX
// TZ rule that TZif data carries for the instants after its last
// transition, such as the current years in slim tzdata.
func ruleOnlyZone(t *testing.T, name, rule string) *time.Location {
	t.Helper()
	// Header and data, for version 1 and again for version 2: no
	// transitions, one local time type (UTC) and its empty designation.
	block := append([]byte("TZif2"), make([]byte, 15)...)
	for _, n := range []uint32{0, 0, 0, 0, 1, 1} { // isut, isstd, leap, time, type, char counts
		block = binary.BigEndian.AppendUint32(block, n)
	}
	block = append(block, 0, 0, 0, 0, 0, 0, 0)
	loc, err := time.LoadLocationFromTZData(name, slices.Concat(block, block, []byte("\n"+rule+"\n")))
	mustNoErr(t, err)
	return loc
}

func TestEnsureVTimezoneOnce(t *testing.T) {
	t.Parallel()
	loc, _ := time.LoadLocation("Europe/Berlin")
	cal := newCalendar()
	ensureVTimezoneAs(cal, loc.String(), loc, 2025)
	ensureVTimezoneAs(cal, loc.String(), loc, 2026)
	if len(cal.Children) != 1 {
		t.Fatalf("got %d components; want 1", len(cal.Children))
	}
}

// outlookZone is a TZID as Outlook writes it, a display name with commas.
const outlookZone = "(UTC+01:00) Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna"

// outlookTimezone is a VTIMEZONE of Central European time as Outlook writes
// it, with the TZID property value written as tzid, its commas escaped or
// not.
func outlookTimezone(tzid string) []string {
	return []string{
		"BEGIN:VTIMEZONE", "TZID:" + tzid,
		"BEGIN:STANDARD", "DTSTART:16010101T030000", "TZOFFSETFROM:+0200", "TZOFFSETTO:+0100",
		"RRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=10", "END:STANDARD",
		"BEGIN:DAYLIGHT", "DTSTART:16010101T020000", "TZOFFSETFROM:+0100", "TZOFFSETTO:+0200",
		"RRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=3", "END:DAYLIGHT",
		"END:VTIMEZONE",
	}
}

// TestPruneVTimezones checks that only the VTIMEZONEs a TZID parameter
// refers to stay, also one of a VALARM's TRIGGER, one whose TZID has
// commas, escaped as TEXT or not, as Outlook writes them, and one an
// override's RECURRENCE-ID alone still names, such as the zone a series
// was in before a write it kept in place (FR-18).
func TestPruneVTimezones(t *testing.T) {
	t.Parallel()
	event := func(lines ...string) []string {
		return slices.Concat([]string{"BEGIN:VEVENT", "UID:a", "DTSTAMP:20260101T000000Z"}, lines, []string{"END:VEVENT"})
	}
	alarm := []string{
		"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Soon",
		"TRIGGER;VALUE=DATE-TIME;TZID=Europe/Berlin:20261028T094500", "END:VALARM",
	}
	outlookStart := `DTSTART;TZID="` + outlookZone + `":20261028T100000`
	tests := []struct {
		name  string
		lines []string
		want  []string // the TZIDs of the VTIMEZONEs left, as written
	}{
		{
			name:  "start and alarm",
			lines: slices.Concat(berlinTimezone, londonTimezone, event(slices.Concat([]string{"DTSTART;TZID=Europe/Berlin:20261028T100000"}, alarm)...)),
			want:  []string{"Europe/Berlin"},
		},
		{
			name:  "alarm only",
			lines: slices.Concat(berlinTimezone, londonTimezone, event(slices.Concat([]string{"DTSTART:20261028T090000Z"}, alarm)...)),
			want:  []string{"Europe/Berlin"},
		},
		{
			// The series is in Berlin now; its exception still names its event in London.
			name: "override in the old zone",
			lines: slices.Concat(berlinTimezone, londonTimezone, tokyoTimezone,
				event("DTSTART;TZID=Europe/Berlin:20261028T100000", "RRULE:FREQ=WEEKLY"),
				event("RECURRENCE-ID;TZID=Europe/London:20261104T090000", "DTSTART:20261104T120000Z")),
			want: []string{"Europe/Berlin", "Europe/London"},
		},
		{
			name:  "commas unescaped",
			lines: slices.Concat(outlookTimezone(outlookZone), londonTimezone, event(outlookStart)),
			want:  []string{outlookZone},
		},
		{
			name:  "commas escaped",
			lines: slices.Concat(outlookTimezone(strings.ReplaceAll(outlookZone, ",", `\,`)), londonTimezone, event(outlookStart)),
			want:  []string{strings.ReplaceAll(outlookZone, ",", `\,`)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cal := mustParse(t, ics(tt.lines...))
			pruneVTimezones(cal)
			var zones []string
			for _, c := range cal.Children {
				if c.Name == ical.CompTimezone {
					zones = append(zones, c.Props.Get(ical.PropTimezoneID).Value)
				}
			}
			if !slices.Equal(zones, tt.want) || mainComponent(cal, ical.CompEvent) == nil {
				t.Errorf("VTIMEZONEs %q, event %v; want %q and the event", zones, mainComponent(cal, ical.CompEvent) != nil, tt.want)
			}
		})
	}
}

// TestFindVTimezoneWithCommas checks that a VTIMEZONE whose TZID has
// commas, escaped as TEXT or not, is found by the TZID parameter that names
// it, so that ensureVTimezoneAs adds no second one (FR-18).
func TestFindVTimezoneWithCommas(t *testing.T) {
	t.Parallel()
	const tzid = "Custom, Zone/Europe/Berlin" // resolves to Europe/Berlin
	berlin, err := time.LoadLocation("Europe/Berlin")
	mustNoErr(t, err)
	for name, written := range map[string]string{"unescaped": tzid, "escaped": strings.ReplaceAll(tzid, ",", `\,`)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cal := mustParse(t, ics(outlookTimezone(written)...))
			if findVTimezone(cal, tzid) == nil {
				t.Errorf("findVTimezone(%q) found nothing for TZID:%s", tzid, written)
			}
			ensureVTimezoneAs(cal, tzid, berlin, 2026)
			if len(cal.Children) != 1 {
				t.Errorf("got %d components; want the VTIMEZONE as written only", len(cal.Children))
			}
		})
	}
}

// TestZoneForms checks the forms a write's zones ask for (FR-18): a nil
// zone keeps the form, and so does the zone the form is in, however its
// TZID is spelled; "" and "UTC" are UTC, "Etc/UTC" its own TZID, any other
// zone its IANA name; an end without a zone of its own follows the start's;
// and when two forms, or a zone sent and a form, are the same zone.
func TestZoneForms(t *testing.T) {
	t.Parallel()
	kept := dateForm{tzid: "Europe/London", param: "/mozilla.org/20050126_1/Europe/London"}
	for zone, want := range map[string]dateForm{
		"":              {},
		"UTC":           {},
		"GMT":           {},
		"Etc/UTC":       {param: "Etc/UTC"},
		"Europe/Berlin": {tzid: "Europe/Berlin"},
		"Asia/Calcutta": {tzid: "Asia/Calcutta"},
	} {
		if got := sentForm(zone); got != want {
			t.Errorf("sentForm(%q) = %+v; want %+v", zone, got, want)
		}
	}
	berlin := dateForm{tzid: "Europe/Berlin"}
	for _, tt := range []struct {
		name      string
		got, want dateForm
	}{
		{"formFor nil", formFor(nil, kept), kept},
		{"formFor its zone", formFor(ptr("Europe/London"), kept), kept},
		{"formFor zone", formFor(ptr("Europe/Berlin"), kept), berlin},
		{"formFor empty", formFor(ptr(""), kept), dateForm{}},
		{"endFormFor own", endFormFor(ptr("Asia/Tokyo"), ptr("Europe/Berlin"), kept), dateForm{tzid: "Asia/Tokyo"}},
		{"endFormFor start's", endFormFor(nil, ptr("Europe/Berlin"), kept), berlin},
		{"endFormFor start's UTC", endFormFor(nil, ptr(""), kept), dateForm{}},
		{"endFormFor kept", endFormFor(nil, nil, kept), kept},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %+v; want %+v", tt.name, tt.got, tt.want)
		}
	}
	for _, tt := range []struct {
		a, b dateForm
		same bool
	}{
		{dateForm{}, dateForm{}, true},
		{berlin, dateForm{tzid: "Europe/Berlin", param: "Europe/Berlin"}, true},
		{sentForm("Etc/UTC"), dateForm{tzid: "UTC", param: "Etc/UTC"}, true},
		{kept, dateForm{tzid: "Europe/London"}, true},
		{dateForm{tzid: "UTC", param: "UTC"}, dateForm{tzid: "UTC", param: "Etc/UTC"}, true},
		{dateForm{param: "Mars/Olympus"}, dateForm{param: "Mars/Olympus"}, true},
		{dateForm{param: "Mars/Olympus"}, dateForm{param: "Mars/Phobos"}, false},
		{dateForm{param: "Mars/Olympus"}, dateForm{}, false},
		{dateForm{param: "Mars/Olympus"}, berlin, false},
		{dateForm{}, dateForm{tzid: "UTC", param: "UTC"}, false},
		{dateForm{}, dateForm{floating: true}, false},
		{dateForm{}, dateForm{allDay: true}, false},
		{berlin, dateForm{tzid: "Europe/Paris"}, false},
	} {
		if got := sameZoneForm(tt.a, tt.b); got != tt.same || sameZoneForm(tt.b, tt.a) != tt.same {
			t.Errorf("sameZoneForm(%+v, %+v) = %v; want %v", tt.a, tt.b, got, tt.same)
		}
	}
	utc := dateForm{tzid: "UTC", param: "UTC"}
	for _, tt := range []struct {
		sent string
		kept dateForm
		same bool
	}{
		{"Europe/London", kept, true},
		{"Europe/Paris", kept, false},
		{"UTC", dateForm{}, true},
		{"UTC", utc, true},
		{"UTC", dateForm{tzid: "UTC", param: "Etc/UTC"}, true},
		{"", dateForm{}, true},
		{"", utc, false},
		{"Etc/UTC", utc, true},
		{"Etc/UTC", dateForm{}, false},
		{"UTC", dateForm{floating: true}, false},
		{"", dateForm{floating: true}, false},
		{"UTC", dateForm{allDay: true}, false},
		{"UTC", kept, false},
	} {
		if got := sentIsKept(tt.sent, tt.kept); got != tt.same {
			t.Errorf("sentIsKept(%q, %+v) = %v; want %v", tt.sent, tt.kept, got, tt.same)
		}
	}
}

func TestFormatOffset(t *testing.T) {
	t.Parallel()
	tests := map[int]string{0: "+0000", 3600: "+0100", -18000: "-0500", 19800: "+0530", 3661: "+010101"}
	for in, want := range tests {
		if got := formatOffset(in); got != want {
			t.Errorf("formatOffset(%d) = %q; want %q", in, got, want)
		}
	}
}

// TestSpanAddToSkippedTime checks that a duration in days ends on the wall
// clock, read as RFC 5545 section 3.3.5 reads it where the zone skips that
// time: an hour later that night, also west of UTC (#8, FR-18).
func TestSpanAddToSkippedTime(t *testing.T) {
	t.Parallel()
	ny := loadLocation("America/New_York")
	if got := (span{days: 1, exact: time.Minute}).addTo(time.Date(2026, 3, 7, 2, 30, 0, 0, ny)); !got.Equal(date(2026, 3, 8, 7, 31)) {
		t.Errorf("addTo = %v; want 2026-03-08T07:31Z", got)
	}
}

func TestParseDuration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in      string
		want    span
		wantErr bool
	}{
		{in: "PT1H30M", want: span{exact: 90 * time.Minute}},
		{in: "P1D", want: span{days: 1}},
		{in: "P1W", want: span{days: 7}},
		{in: "+P1DT2H3M4S", want: span{days: 1, exact: 2*time.Hour + 3*time.Minute + 4*time.Second}},
		{in: "-PT15M", want: span{exact: -15 * time.Minute}},
		{in: "PT", wantErr: true},
		{in: "1H", wantErr: true},
		{in: "P1H", wantErr: true},
		{in: "PTH", wantErr: true},
		{in: "PT99999999H", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got, err := parseDuration(tt.in)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("parseDuration(%q) = %+v, %v; want %+v, err=%v", tt.in, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// TestWindowsZones checks that every Windows zone of the mapping resolves to
// the IANA zone it maps to, and pins rows copied from CLDR 48's
// windowsZones.xml, territory 001, apart from the map, so that a wrong entry
// fails (#12, FR-18).
func TestWindowsZones(t *testing.T) {
	t.Parallel()
	if len(windowsZones) != 139 {
		t.Fatalf("got %d mappings; want 139 from CLDR 48", len(windowsZones))
	}
	check := func(t *testing.T, name, want string) {
		t.Helper()
		got := resolveLocation(name)
		if got == nil { // on its own: a nil Location's String is "UTC"
			t.Fatalf("resolveLocation(%q) = nil; want %s", name, want)
		}
		if got.String() != want {
			t.Fatalf("resolveLocation(%q) = %s; want %s", name, got, want)
		}
	}
	for name, iana := range windowsZones {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "UTC" {
				// Read as time.UTC before the lookup, not as the map's Etc/UTC.
				iana = time.UTC.String()
			}
			check(t, name, iana)
		})
	}
	pinned := []struct{ name, iana string }{
		{name: "W. Europe Standard Time", iana: "Europe/Berlin"},
		{name: "Romance Standard Time", iana: "Europe/Paris"},
		{name: "GMT Standard Time", iana: "Europe/London"},
		{name: "FLE Standard Time", iana: "Europe/Kiev"},
		{name: "Eastern Standard Time", iana: "America/New_York"},
		{name: "Pacific Standard Time", iana: "America/Los_Angeles"},
		{name: "E. South America Standard Time", iana: "America/Sao_Paulo"},
		{name: "South Africa Standard Time", iana: "Africa/Johannesburg"},
		{name: "India Standard Time", iana: "Asia/Calcutta"},
		{name: "Tokyo Standard Time", iana: "Asia/Tokyo"},
		{name: "AUS Eastern Standard Time", iana: "Australia/Sydney"},
		{name: "UTC+12", iana: "Etc/GMT-12"},
		{name: "Dateline Standard Time", iana: "Etc/GMT+12"},
	}
	for _, tt := range pinned {
		t.Run("CLDR "+tt.name, func(t *testing.T) {
			t.Parallel()
			check(t, tt.name, tt.iana)
		})
	}
}

func TestParseDateValue(t *testing.T) {
	t.Parallel()
	berlin, _ := time.LoadLocation("Europe/Berlin")
	tests := []struct {
		name     string
		value    string
		tzid     string
		want     time.Time
		allDay   bool
		wantTZ   string
		floating bool
		wantErr  bool
	}{
		{name: "date", value: "20250305", want: date(2025, 3, 5, 0, 0), allDay: true},
		{name: "utc", value: "20250305T101500Z", want: date(2025, 3, 5, 10, 15)},
		{name: "floating", value: "20250305T101500", want: date(2025, 3, 5, 10, 15), floating: true},
		{name: "tzid", value: "20250305T101500", tzid: "Europe/Berlin", want: time.Date(2025, 3, 5, 10, 15, 0, 0, berlin), wantTZ: "Europe/Berlin"},
		{name: "prefixed tzid", value: "20250305T101500", tzid: "/mozilla.org/20050126_1/Europe/Berlin", want: time.Date(2025, 3, 5, 10, 15, 0, 0, berlin), wantTZ: "Europe/Berlin"},
		{name: "windows winter", value: "20250305T101500", tzid: "W. Europe Standard Time", want: date(2025, 3, 5, 9, 15), wantTZ: "Europe/Berlin"},
		{name: "windows summer", value: "20250705T101500", tzid: "W. Europe Standard Time", want: date(2025, 7, 5, 8, 15), wantTZ: "Europe/Berlin"},
		{name: "unknown tzid is UTC", value: "20250305T101500", tzid: "Unknown Standard Time", want: date(2025, 3, 5, 10, 15)},
		{name: "utc tzid", value: "20250305T101500", tzid: "UTC", want: date(2025, 3, 5, 10, 15), wantTZ: "UTC"},
		{name: "bad date", value: "2025030X", wantErr: true},
		{name: "bad utc", value: "2025-03-05Z", wantErr: true},
		{name: "bad local", value: "garbage-value", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			params := ical.Params{}
			if tt.tzid != "" {
				params.Set(ical.ParamTimezoneID, tt.tzid)
			}
			got, err := parseDateValue(tt.value, params)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			mustNoErr(t, err)
			if !got.t.Equal(tt.want) || got.allDay != tt.allDay || got.tzid != tt.wantTZ {
				t.Fatalf("got %+v; want %s allDay=%v tz=%q", got, tt.want, tt.allDay, tt.wantTZ)
			}
			// The form keeps the TZID parameter verbatim, resolvable or not (FR-17).
			if got.param != tt.tzid || got.floating != tt.floating {
				t.Fatalf("got param %q, floating %v; want %q, %v", got.param, got.floating, tt.tzid, tt.floating)
			}
		})
	}
	if _, err := parseDateProp(nil); err == nil {
		t.Fatal("expected error for missing property")
	}
	p := ical.NewProp(ical.PropExceptionDates)
	p.Value = "20250101T000000Z/PT1H,bad"
	if _, err := parseDateList(p); err == nil {
		t.Fatal("expected error for invalid list")
	}
}

// TestZoned checks that a wall clock reads as RFC 5545 section 3.3.5 says:
// a time a change to summer time skips takes the UTC offset before the
// change, so it shows an hour later; one a change back repeats is the
// first of the two; and the zone's own offsets count, also a change by half
// an hour (#8, FR-18).
func TestZoned(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, zone string
		wall, want time.Time
	}{
		{"skipped in Berlin", "Europe/Berlin", date(2026, 3, 29, 2, 30), date(2026, 3, 29, 1, 30)},
		{"just after the change in Berlin", "Europe/Berlin", date(2026, 3, 29, 3, 30), date(2026, 3, 29, 1, 30)},
		{"just before the change in Berlin", "Europe/Berlin", date(2026, 3, 29, 1, 30), date(2026, 3, 29, 0, 30)},
		{"skipped in New York", "America/New_York", date(2026, 3, 8, 2, 30), date(2026, 3, 8, 7, 30)},
		{"repeated in Berlin", "Europe/Berlin", date(2026, 10, 25, 2, 30), date(2026, 10, 25, 0, 30)},
		{"repeated in New York", "America/New_York", date(2026, 11, 1, 1, 30), date(2026, 11, 1, 5, 30)},
		{"skipped on Lord Howe, by half an hour", "Australia/Lord_Howe", date(2026, 10, 4, 2, 15), date(2026, 10, 3, 15, 45)},
		{"summer in Berlin", "Europe/Berlin", date(2026, 7, 1, 9, 0), date(2026, 7, 1, 7, 0)},
		{"UTC", "UTC", date(2026, 3, 29, 2, 30), date(2026, 3, 29, 2, 30)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			loc := loadLocation(tt.zone)
			got := zoned(tt.wall, loc)
			if !got.Equal(tt.want) || got.Location() != loc {
				t.Errorf("zoned(%s, %s) = %v; want %v in %s", tt.wall.Format(icalDateTime), tt.zone, got, tt.want, tt.zone)
			}
		})
	}
}

// TestParseDateValueSkippedAndRepeated checks that a value keeps the wall
// clock it is written with, also one its zone skips, and reads its instant
// as RFC 5545 section 3.3.5 says; a UTC value has no wall clock of its own
// (#8, FR-18).
func TestParseDateValueSkippedAndRepeated(t *testing.T) {
	t.Parallel()
	ny, berlin := loadLocation("America/New_York"), loadLocation("Europe/Berlin")
	parse := func(v, tzid string) dateValue {
		t.Helper()
		params := ical.Params{}
		if tzid != "" {
			params.Set(ical.ParamTimezoneID, tzid)
		}
		d, err := parseDateValue(v, params)
		mustNoErr(t, err)
		return d
	}
	tests := []struct {
		name       string
		d          dateValue
		want, wall time.Time
	}{
		{"skipped", parse("20260308T023000", "America/New_York"), date(2026, 3, 8, 7, 30), date(2026, 3, 8, 2, 30)},
		{"repeated", parse("20261025T023000", "Europe/Berlin"), date(2026, 10, 25, 0, 30), date(2026, 10, 25, 2, 30)},
		{"floating", parse("20260308T023000", ""), date(2026, 3, 8, 2, 30), date(2026, 3, 8, 2, 30)},
		{"date", parse("20260308", ""), date(2026, 3, 8, 0, 0), date(2026, 3, 8, 0, 0)},
		{"utc", parse("20260308T073000Z", ""), date(2026, 3, 8, 7, 30), time.Time{}},
	}
	for _, tt := range tests {
		if !tt.d.t.Equal(tt.want) || !tt.d.wall.Equal(tt.wall) {
			t.Errorf("%s: t = %v, wall = %v; want %v, %v", tt.name, tt.d.t, tt.d.wall, tt.want, tt.wall)
		}
	}
	skipped := tests[0].d
	for _, c := range []struct {
		loc  *time.Location
		want time.Time
	}{{ny, date(2026, 3, 8, 2, 30)}, {time.UTC, date(2026, 3, 8, 7, 30)}, {berlin, date(2026, 3, 8, 8, 30)}} {
		if got := skipped.wallIn(c.loc); !got.Equal(c.want) || got.Location() != time.UTC {
			t.Errorf("wallIn(%s) = %v; want %v", c.loc, got, c.want)
		}
	}
}

func TestLoadLocation(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Europe/Berlin":          "Europe/Berlin",
		`"America/New_York"`:     "America/New_York",
		"GMT":                    "UTC",
		"Local":                  "",
		"":                       "",
		"../../etc/passwd":       "",
		strings.Repeat("x", 200): "",
		"/freeassociation.sourceforge.net/Tzfile/Europe/Vienna": "Europe/Vienna",
	} {
		got := loadLocation(in)
		name := ""
		if got != nil {
			name = got.String()
		}
		if name != want {
			t.Errorf("loadLocation(%q) = %q; want %q", in, name, want)
		}
	}
}

// TestShiftDateProp checks that shiftDatePropBy keeps each value's form:
// lists, PERIOD values and garbage, here for a UTC series moved one hour or
// two days later (FR-17).
func TestShiftDateProp(t *testing.T) {
	t.Parallel()
	st := dateValue{t: date(2025, 3, 3, 10, 0)}
	by := func(d time.Duration) func(dateValue) dateValue {
		mv, err := wallShift("FREQ=WEEKLY", st, date(2025, 3, 3, 10, 0), dateValue{t: date(2025, 3, 3, 10, 0)}, dateValue{t: date(2025, 3, 3, 10, 0).Add(d)}, time.UTC)
		mustNoErr(t, err)
		return mv.shift
	}
	tests := []struct {
		value, tzid, want string
		allDay            bool
	}{
		{value: "20250310T100000Z,20250317T100000Z", want: "20250310T110000Z,20250317T110000Z"},
		{value: "20250310T100000", tzid: "Europe/Berlin", want: "20250310T110000"},
		{value: "20250310", allDay: true, want: "20250310"},
		{value: "20250310T100000Z/PT1H", want: "20250310T100000Z/PT1H"},
		{value: "garbage", want: "garbage"},
	}
	for _, tt := range tests {
		p := ical.NewProp(ical.PropExceptionDates)
		p.Value = tt.value
		if tt.tzid != "" {
			p.Params.Set(ical.ParamTimezoneID, tt.tzid)
		}
		shiftDatePropBy(p, by(time.Hour))
		if p.Value != tt.want {
			t.Errorf("shift(%q) = %q; want %q", tt.value, p.Value, tt.want)
		}
	}
	p := ical.NewProp(ical.PropExceptionDates)
	p.Value = "20250310"
	shiftDatePropBy(p, by(48*time.Hour))
	if p.Value != "20250312" {
		t.Errorf("date shift = %q", p.Value)
	}
}

// TestWallShift checks how wallShift moves each form of a value of a
// series in Europe/Berlin by one calendar day, across the change to
// summer time on 2026-03-29 (spec section 3 item 2, FR-17).
func TestWallShift(t *testing.T) {
	t.Parallel()
	berlin := loadLocation("Europe/Berlin")
	st := dateValue{t: time.Date(2026, 1, 2, 9, 0, 0, 0, berlin), tzid: "Europe/Berlin", param: "Europe/Berlin"}

	tests := []struct {
		name  string
		value string
		param string
		want  string
	}{
		{"DTSTART", "20260102T090000", "Europe/Berlin", "20260103T090000"},
		{"TZID across the change", "20260328T090000", "Europe/Berlin", "20260329T090000"},
		{"UTC on the series' wall clock", "20260328T080000Z", "", "20260329T070000Z"},
		{"TZID of another zone on the series' wall clock", "20260328T040000", "America/New_York", "20260329T030000"},
		{"floating on its own wall clock", "20260328T090000", "", "20260329T090000"},
		{"unknown TZID on its own wall clock", "20260328T090000", "Mars/Olympus", "20260329T090000"},
		{"DATE by the days only", "20260328", "", "20260329"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Shown on Friday 03-27, moved to Saturday 03-28, both 09:00 CET: one
			// day later, which takes values on 03-28 into summer time.
			mv, err := wallShift("FREQ=WEEKLY;BYDAY=FR", st, date(2026, 3, 27, 8, 0), dateValue{t: date(2026, 3, 27, 8, 0)}, dateValue{t: date(2026, 3, 28, 8, 0)}, berlin)
			mustNoErr(t, err)
			p := ical.Prop{Value: tt.value, Params: ical.Params{}}
			if tt.param != "" {
				p.Params.Set(ical.ParamTimezoneID, tt.param)
			}
			shiftDatePropBy(&p, mv.shift)
			if p.Value != tt.want || mv.lost {
				t.Errorf("shifted %s = %s, lost %v; want %s", tt.value, p.Value, mv.lost, tt.want)
			}
		})
	}
}

// TestDateShift checks how dateShift counts the change of date of a moved
// event: from its RECURRENCE-ID, by the calendar days it moved, in calendar
// months and days for a monthly or yearly rule without BY parts, in
// calendar days otherwise; and that a monthly rule refuses a change of date
// from an event on another day of the month than DTSTART's (spec section 3
// items 1 and 2, FR-17).
func TestDateShift(t *testing.T) {
	t.Parallel()
	mar30, apr2 := date(2026, 3, 30, 7, 0), date(2026, 4, 2, 7, 0)
	feb15, feb28, mar1 := date(2026, 2, 15, 8, 0), date(2026, 2, 28, 8, 0), date(2026, 3, 1, 8, 0)
	jan15, jan31, feb1 := date(2026, 1, 15, 8, 0), date(2026, 1, 31, 8, 0), date(2026, 2, 1, 8, 0)
	byMonth := func(months, days int) dateMove { return dateMove{months: months, days: days, byMonth: true} }
	tests := []struct {
		name                 string
		rule                 string
		start, rid, from, to time.Time // a zero rid: the event is shown at it; a zero start: on rid
		want                 dateMove
		err                  error
	}{
		{"monthly", "FREQ=MONTHLY", time.Time{}, time.Time{}, mar30, apr2, byMonth(1, -28), nil},
		{"monthly back", "FREQ=MONTHLY", time.Time{}, time.Time{}, apr2, mar30, byMonth(-1, 28), nil},
		{"monthly with interval and count", "FREQ=MONTHLY;INTERVAL=2;COUNT=5", time.Time{}, time.Time{}, mar30, apr2, byMonth(1, -28), nil},
		{"yearly into the next year", "FREQ=YEARLY", time.Time{}, time.Time{}, date(2026, 12, 30, 8, 0), date(2027, 1, 2, 8, 0), byMonth(1, -28), nil},
		{"monthly, an exception shown on another day", "FREQ=MONTHLY", time.Time{}, feb15, feb28, mar1, byMonth(0, 1), nil},
		{"monthly, an exception moved across a month end", "FREQ=MONTHLY", time.Time{}, jan31, date(2026, 2, 2, 8, 0), date(2026, 2, 5, 8, 0), byMonth(1, -28), nil},
		{"monthly, from an event off DTSTART's day of the month", "FREQ=MONTHLY", jan15, time.Time{}, jan31, feb1, dateMove{}, errMoveOffDay},
		{"yearly, from an event off DTSTART's day of the month", "FREQ=YEARLY", jan15, time.Time{}, jan31, feb1, dateMove{}, errMoveOffDay},
		{"monthly, the clock time only of an event off DTSTART's day", "FREQ=MONTHLY", jan15, time.Time{}, jan31, jan31.Add(time.Hour), byMonth(0, 0), nil},
		{"monthly on fixed days", "FREQ=MONTHLY;BYMONTHDAY=30", time.Time{}, time.Time{}, mar30, apr2, dateMove{days: 3}, nil},
		{"monthly on fixed days, off DTSTART's day", "FREQ=MONTHLY;BYMONTHDAY=15,31", jan15, time.Time{}, jan31, feb1, dateMove{days: 1}, nil},
		{"weekly", "FREQ=WEEKLY", time.Time{}, time.Time{}, mar30, apr2, dateMove{days: 3}, nil},
		{"weekly, an exception shown on another day", "FREQ=WEEKLY", time.Time{}, feb15, feb28, mar1, dateMove{days: 1}, nil},
		{"weekly, off DTSTART's day of the month", "FREQ=WEEKLY", jan15, time.Time{}, jan31, feb1, dateMove{days: 1}, nil},
		{"no rule", "", time.Time{}, time.Time{}, mar30, apr2, dateMove{days: 3}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rid := tt.rid
			if rid.IsZero() {
				rid = tt.from
			}
			start := tt.start
			if start.IsZero() {
				start = rid
			}
			got, err := dateShift(tt.rule, start, rid, tt.from, tt.to)
			if got != tt.want || !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Errorf("dateShift(%q) = %+v, %v; want %+v, %v", tt.rule, got, err, tt.want, tt.err)
			}
		})
	}
	if !errors.Is(errMoveOffDay, domain.ErrSeriesMoveUnsupported) {
		t.Errorf("%v is no %v", errMoveOffDay, domain.ErrSeriesMoveUnsupported)
	}
}

// TestDateMoveDate checks where dateMove.date moves a date, and that a
// change counted in months and days fails where it names a day that month
// lacks (spec section 3 item 2, FR-17).
func TestDateMoveDate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		mv   dateMove
		from time.Time
		want time.Time
		ok   bool
	}{
		{"a month less a day, onto the 30th", dateMove{months: 1, days: -1, byMonth: true}, date(2026, 3, 31, 9, 0), date(2026, 4, 30, 0, 0), true},
		{"a month less a day, onto February 30", dateMove{months: 1, days: -1, byMonth: true}, date(2026, 1, 31, 9, 0), date(2026, 3, 2, 0, 0), false},
		{"onto February 29 in a leap year", dateMove{months: -1, days: 28, byMonth: true}, date(2028, 3, 1, 9, 0), date(2028, 2, 29, 0, 0), true},
		{"onto February 29 in a common year", dateMove{months: -1, days: 28, byMonth: true}, date(2026, 3, 1, 9, 0), date(2026, 3, 1, 0, 0), false},
		{"past the month's last day", dateMove{days: 1, byMonth: true}, date(2026, 1, 31, 9, 0), date(2026, 2, 1, 0, 0), false},
		{"before the month's first day", dateMove{days: -15, byMonth: true}, date(2026, 1, 15, 9, 0), date(2025, 12, 31, 0, 0), false},
		{"from the 30th to the 2nd", dateMove{months: 1, days: -28, byMonth: true}, date(2026, 1, 30, 9, 0), date(2026, 2, 2, 0, 0), true},
		{"into the next year", dateMove{months: 1, byMonth: true}, date(2026, 12, 31, 9, 0), date(2027, 1, 31, 0, 0), true},
		{"calendar days past the month's last day", dateMove{days: 3}, date(2026, 1, 31, 9, 0), date(2026, 2, 3, 0, 0), true},
		{"calendar days before the month's first day", dateMove{days: -15}, date(2026, 1, 15, 9, 0), date(2025, 12, 31, 0, 0), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			y, m, d, ok := tt.mv.date(tt.from)
			if got := time.Date(y, m, d, 0, 0, 0, 0, time.UTC); !got.Equal(tt.want) || ok != tt.ok {
				t.Errorf("date(%s) = %s, %v; want %s, %v", tt.from, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// TestSeriesMoveLost checks when seriesMove.shift tells that a value left
// its month: on DTSTART's day of the month, or with a change of month, but
// not for a value on another day that days alone carry into the next month
// (spec section 3 item 2, FR-17).
func TestSeriesMoveLost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		mv    dateMove
		value time.Time
		want  time.Time
		lost  bool
	}{
		{"days alone, on DTSTART's day", dateMove{days: 16, byMonth: true}, date(2026, 2, 15, 9, 0), date(2026, 3, 3, 9, 0), true},
		{"days alone, on another day", dateMove{days: 1, byMonth: true}, date(2026, 12, 31, 9, 0), date(2027, 1, 1, 9, 0), false},
		{"days alone, staying in the month", dateMove{days: 1, byMonth: true}, date(2026, 2, 15, 9, 0), date(2026, 2, 16, 9, 0), false},
		{"a month back, on another day", dateMove{months: -1, days: 27, byMonth: true}, date(2026, 12, 31, 9, 0), date(2026, 12, 28, 9, 0), true},
		{"a month on, on DTSTART's day", dateMove{months: 1, days: -1, byMonth: true}, date(2026, 1, 15, 9, 0), date(2026, 2, 14, 9, 0), false},
		{"calendar days, on DTSTART's day", dateMove{days: 16}, date(2026, 2, 15, 9, 0), date(2026, 3, 3, 9, 0), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mv := &seriesMove{loc: time.UTC, to: time.UTC, date: tt.mv, day: 15}
			if got := mv.shift(dateValue{t: tt.value}).t; !got.Equal(tt.want) || mv.lost != tt.lost {
				t.Errorf("shift(%s) = %s, lost %v; want %s, %v", tt.value, got, mv.lost, tt.want, tt.lost)
			}
		})
	}
}

// TestShiftEvents checks that seriesMove.shiftEvents tells of a move that
// puts an event of the rule on a day its month lacks, also beyond the
// first year, and only of an event the rule has (spec section 3 item 2,
// FR-17).
func TestShiftEvents(t *testing.T) {
	t.Parallel()
	on := func(y int, m time.Month, d int) dateValue { return dateValue{t: date(y, m, d, 9, 0)} }
	tests := []struct {
		name string
		rule string
		st   dateValue
		mv   dateMove
		lost bool
	}{
		{"monthly from the 15th to the 31st", "FREQ=MONTHLY", on(2026, 1, 15), dateMove{days: 16, byMonth: true}, true},
		{"monthly from the 15th to the 31st, ending in January", "FREQ=MONTHLY;COUNT=1", on(2026, 1, 15), dateMove{days: 16, byMonth: true}, false},
		{"monthly from the 31st to the 30th", "FREQ=MONTHLY", on(2026, 1, 31), dateMove{days: -1, byMonth: true}, false},
		{"every 12 months on the 31st, by a month less a day", "FREQ=MONTHLY;INTERVAL=12", on(2026, 3, 31), dateMove{months: 1, days: -1, byMonth: true}, false},
		{"yearly onto February 29 from a leap year", "FREQ=YEARLY", on(2028, 3, 1), dateMove{months: -1, days: 28, byMonth: true}, true},
		{"every 4 years onto February 29 in leap years", "FREQ=YEARLY;INTERVAL=4;UNTIL=20961231T000000Z", on(2028, 3, 1), dateMove{months: -1, days: 28, byMonth: true}, false},
		{"monthly in calendar days", "FREQ=MONTHLY;BYMONTHDAY=15", on(2026, 1, 15), dateMove{days: 16}, false},
		{"a rule Lucid can't read", "FREQ=MONTHLY;BYDAY=XX", on(2026, 1, 15), dateMove{days: 16, byMonth: true}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mv := &seriesMove{loc: time.UTC, to: time.UTC, date: tt.mv, day: tt.st.t.Day()}
			mv.shiftEvents(tt.rule, tt.st)
			if mv.lost != tt.lost {
				t.Errorf("lost = %v; want %v", mv.lost, tt.lost)
			}
		})
	}
}

// TestToggledStart checks the new DTSTART of a series whose all-day flag
// "all events" changes: moved by dates, each read where it is meant, and
// made timed at the clock time entered in the request's zone (spec section
// 3 item 4, FR-17).
func TestToggledStart(t *testing.T) {
	t.Parallel()
	berlin, newYork := loadLocation("Europe/Berlin"), loadLocation("America/New_York")
	timed := dateValue{t: time.Date(2026, 9, 4, 9, 0, 0, 0, berlin), tzid: "Europe/Berlin", param: "Europe/Berlin"}
	monthly := dateValue{t: time.Date(2026, 1, 30, 9, 0, 0, 0, berlin), tzid: "Europe/Berlin", param: "Europe/Berlin"}
	allDay := dateValue{t: date(2026, 1, 2, 0, 0), allDay: true}
	mid15 := dateValue{t: time.Date(2026, 1, 15, 9, 0, 0, 0, berlin), tzid: "Europe/Berlin", param: "Europe/Berlin"}
	allDay15 := dateValue{t: date(2026, 1, 15, 0, 0), allDay: true}
	on31st := dateValue{t: time.Date(2026, 1, 31, 9, 0, 0, 0, berlin), tzid: "Europe/Berlin", param: "Europe/Berlin"}
	allDay31st := dateValue{t: date(2026, 1, 31, 0, 0), allDay: true}
	tests := []struct {
		name      string
		rule      string
		st        dateValue
		rid, from time.Time // a zero rid: the event is shown at it
		start     time.Time
		tz        string
		want      time.Time
		err       error
	}{
		{"made all-day, same date", "FREQ=WEEKLY", timed, time.Time{}, date(2026, 11, 6, 8, 0), date(2026, 11, 6, 0, 0), "", date(2026, 9, 4, 0, 0), nil},
		{"made all-day, a day later", "FREQ=WEEKLY", timed, time.Time{}, date(2026, 11, 6, 8, 0), date(2026, 11, 7, 0, 0), "", date(2026, 9, 5, 0, 0), nil},
		{"made all-day, monthly by months", "FREQ=MONTHLY", monthly, time.Time{}, date(2026, 3, 30, 7, 0), date(2026, 5, 1, 0, 0), "", date(2026, 3, 1, 0, 0), nil},
		{"made all-day, monthly from an exception on another day", "FREQ=MONTHLY", mid15, date(2026, 2, 15, 8, 0), date(2026, 2, 28, 8, 0), date(2026, 3, 1, 0, 0), "", date(2026, 1, 16, 0, 0), nil},
		{"made timed in summer time", "FREQ=WEEKLY", allDay, time.Time{}, date(2026, 4, 3, 0, 0), date(2026, 4, 3, 7, 0), "Europe/Berlin", time.Date(2026, 1, 2, 9, 0, 0, 0, berlin), nil},
		{"made timed west of UTC", "FREQ=WEEKLY", allDay, time.Time{}, date(2026, 4, 3, 0, 0), date(2026, 4, 3, 13, 0), "America/New_York", time.Date(2026, 1, 2, 9, 0, 0, 0, newYork), nil},
		{"made timed without a zone", "FREQ=WEEKLY", allDay, time.Time{}, date(2026, 4, 3, 0, 0), date(2026, 4, 3, 9, 30), "", date(2026, 1, 2, 9, 30), nil},
		{"made timed, monthly from an exception on another day", "FREQ=MONTHLY", allDay15, date(2026, 2, 15, 0, 0), date(2026, 2, 28, 0, 0), date(2026, 3, 1, 8, 0), "Europe/Berlin", time.Date(2026, 1, 16, 9, 0, 0, 0, berlin), nil},
		{"made all-day, monthly from an event off DTSTART's day", "FREQ=MONTHLY", mid15, time.Time{}, date(2026, 1, 31, 8, 0), date(2026, 2, 1, 0, 0), "", time.Time{}, errMoveOffDay},
		{"made timed, monthly from an event off DTSTART's day", "FREQ=MONTHLY", allDay15, time.Time{}, date(2026, 1, 31, 0, 0), date(2026, 2, 1, 8, 0), "Europe/Berlin", time.Time{}, errMoveOffDay},
		{"made all-day, monthly onto February 30", "FREQ=MONTHLY", on31st, time.Time{}, date(2026, 3, 31, 7, 0), date(2026, 4, 30, 0, 0), "", time.Time{}, errMoveOffMonth},
		{"made timed, monthly onto February 30", "FREQ=MONTHLY", allDay31st, time.Time{}, date(2026, 3, 31, 0, 0), date(2026, 4, 30, 7, 0), "Europe/Berlin", time.Time{}, errMoveOffMonth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rid := tt.rid
			if rid.IsZero() {
				rid = tt.from
			}
			in := domain.EventInput{Start: tt.start, AllDay: !tt.st.allDay}
			at, err := toggledStart(tt.rule, tt.st, rid, dateValue{t: tt.from}, in, sentForm(tt.tz).zone())
			got := at.t
			if !got.Equal(tt.want) || got.Location().String() != tt.want.Location().String() ||
				!errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) {
				t.Errorf("toggledStart = %s, %v; want %s, %v", got, err, tt.want, tt.err)
			}
		})
	}
}

func TestHelpers(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"HTTP/1.1 200 OK": true, "HTTP/1.1 404 Not Found": false, "": true, "garbage": false,
	} {
		if got := statusOK(in); got != want {
			t.Errorf("statusOK(%q) = %v", in, got)
		}
	}

	base, _ := url.Parse("https://dav.example/home/")
	for _, tt := range []struct {
		href  string
		cross bool
		ok    bool
	}{
		{"/home/cal/", false, true},
		{"cal/", false, true},
		{"https://dav.example/home/cal/", false, true},
		{"https://other.example/home/", false, false},
		{"https://other.example/home/", true, true},
		{"http://dav.example/home/", true, false},
		{"mailto:x@example.com", true, false},
		{"", false, false},
		{"%zz", false, false},
	} {
		_, err := resolveHref(base, tt.href, tt.cross)
		if (err == nil) != tt.ok {
			t.Errorf("resolveHref(%q, %v) err = %v", tt.href, tt.cross, err)
		}
	}

	for _, tt := range []struct {
		err  error
		want error
	}{
		{&statusError{Code: 401}, domain.ErrUnauthorized},
		{&statusError{Code: 410}, domain.ErrNotFound},
		{&statusError{Code: 412}, domain.ErrConflict},
		{&statusError{Code: 500}, domain.ErrUpstream},
		{domain.ErrReadOnly, domain.ErrReadOnly},
		{errors.New("boom"), domain.ErrUpstream},
	} {
		mustErr(t, mapError(tt.err), tt.want)
	}
	if mapError(nil) != nil {
		t.Error("mapError(nil) != nil")
	}
	mustErr(t, mapWriteError(&statusError{Code: 409}), domain.ErrConflict)

	if !canWrite(nil) {
		t.Error("nil privilege set must be writable")
	}
	if uid := newUID(); len(uid) != 36 || uid[14] != '4' {
		t.Errorf("newUID() = %q", uid)
	}
}

func TestMainComponent(t *testing.T) {
	t.Parallel()
	cal := mustParse(t, ics(
		"BEGIN:VEVENT", "UID:1", "DTSTAMP:20250101T000000Z", "RECURRENCE-ID:20250101T000000Z", "SUMMARY:override", "END:VEVENT",
		"BEGIN:VTODO", "UID:2", "DTSTAMP:20250101T000000Z", "END:VTODO",
	))
	if c := mainComponent(cal, ical.CompEvent); c == nil || text(c.Props, ical.PropSummary) != "override" {
		t.Fatalf("mainComponent = %+v", c)
	}
	if c := mainComponent(cal, ical.CompJournal); c != nil {
		t.Fatalf("unexpected component %+v", c)
	}
}
