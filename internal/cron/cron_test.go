package cron

import (
	"testing"
	"time"
)

func TestParseDurationShorthand(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"2h", 2 * time.Hour},
		{"45m", 45 * time.Minute},
		{"30", 30 * time.Minute}, // bare integer => minutes
		{"90m", 90 * time.Minute},
	}
	for _, c := range cases {
		got, err := parseDuration(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("%q: got %v, want %v", c.in, got, c.want)
		}
	}
}

func TestNextFireDuration(t *testing.T) {
	from := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	got, err := nextFire("2h", from)
	if err != nil {
		t.Fatal(err)
	}
	want := from.Add(2 * time.Hour)
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronEveryHour(t *testing.T) {
	loc := time.UTC
	// "0 * * * *" = top of every hour.
	from := time.Date(2024, 6, 15, 12, 30, 0, 0, loc)
	got, err := nextCron("0 * * * *", from)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2024, 6, 15, 13, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronEvery2Hours(t *testing.T) {
	loc := time.UTC
	from := time.Date(2024, 6, 15, 11, 5, 0, 0, loc)
	got, err := nextCron("0 */2 * * *", from)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2024, 6, 15, 12, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronWeekdayOnly(t *testing.T) {
	loc := time.UTC
	// "0 18 * * 1-5" = 18:00 Mon-Fri. 2024-06-15 is a Saturday, so next is Monday.
	from := time.Date(2024, 6, 15, 10, 0, 0, 0, loc) // Saturday
	got, err := nextCron("0 18 * * 1-5", from)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2024, 6, 17, 18, 0, 0, 0, loc) // Monday
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronSundayVia7(t *testing.T) {
	loc := time.UTC
	// "0 9 * * 7" = 9:00 Sunday (7 == Sunday).
	from := time.Date(2024, 6, 15, 10, 0, 0, 0, loc) // Saturday 10:00
	got, err := nextCron("0 9 * * 7", from)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2024, 6, 16, 9, 0, 0, 0, loc) // Sunday 9:00
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronDOMAndDOWOr(t *testing.T) {
	loc := time.UTC
	// "0 12 15 * 1" = 12:00 on the 15th OR any Monday.
	// 2024-06-15 is Saturday. Next Monday is 2024-06-17.
	from := time.Date(2024, 6, 14, 10, 0, 0, 0, loc) // Friday
	got, err := nextCron("0 12 15 * 1", from)
	if err != nil {
		t.Fatal(err)
	}
	// 2024-06-15 is the 15th (Saturday) — matches DOM. Should fire then.
	want := time.Date(2024, 6, 15, 12, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNextCronInvalid(t *testing.T) {
	if _, err := nextCron("99 * * * *", time.Now()); err == nil {
		t.Error("expected error for out-of-range minute")
	}
	if _, err := nextCron("* * * *", time.Now()); err == nil {
		t.Error("expected error for 4-field expression")
	}
}

func TestManagerCreateAndFire(t *testing.T) {
	// Use a temp dir for the store.
	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, MaxSchedules: 10, MaxQueueDepth: 4})
	// Override home resolution by setting Dir directly.
	m.config.Dir = dir
	// Use an in-memory clock we control.
	clock := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return clock }

	ctx := t.Context()
	if err := m.Open(ctx, ""); err != nil {
		t.Fatal(err)
	}

	fired := make(chan string, 4)
	m.SetFireFunc(func(sessionID, prompt, policy string) {
		fired <- prompt
	})

	e, err := m.Create(ctx, CreateArgs{
		Title:    "test",
		Prompt:   "hello",
		Schedule: "1m",
		SessionID: "s1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == "" {
		t.Fatal("empty id")
	}
	// nextFire should be ~1 minute ahead.
	if !e.NextFire.After(clock) {
		t.Errorf("nextFire %v not after clock %v", e.NextFire, clock)
	}

	// Advance the clock past nextFire and call fireDue.
	clock = e.NextFire.Add(time.Second)
	m.now = func() time.Time { return clock }
	m.fireDue()

	select {
	case p := <-fired:
		if p != "hello" {
			t.Errorf("got prompt %q, want %q", p, "hello")
		}
	case <-time.After(time.Second):
		t.Fatal("fire did not fire")
	}

	// After a duration-based fire, the next fire should advance.
	m.mu.Lock()
	got := m.entries[e.ID]
	m.mu.Unlock()
	if got == nil {
		t.Fatal("entry missing after fire")
	}
	if !got.NextFire.After(clock) {
		t.Errorf("recurring nextFire %v not after clock %v", got.NextFire, clock)
	}
}

func TestManagerOneOffDeletes(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, MaxSchedules: 10})
	m.config.Dir = dir
	clock := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return clock }
	ctx := t.Context()
	_ = m.Open(ctx, "")
	m.SetFireFunc(func(string, string, string) {})

	e, err := m.Create(ctx, CreateArgs{
		Title:    "once",
		Prompt:   "one",
		Schedule: "5m",
		OneOff:   true,
		SessionID: "s1",
	})
	if err != nil {
		t.Fatal(err)
	}
	clock = e.NextFire.Add(time.Second)
	m.now = func() time.Time { return clock }
	m.fireDue()
	m.mu.Lock()
	_, exists := m.entries[e.ID]
	m.mu.Unlock()
	if exists {
		t.Error("one-off entry should be deleted after firing")
	}
}

func TestManagerPauseResume(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, MaxSchedules: 10})
	m.config.Dir = dir
	clock := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return clock }
	ctx := t.Context()
	_ = m.Open(ctx, "")
	m.SetFireFunc(func(string, string, string) {})

	e, _ := m.Create(ctx, CreateArgs{Title: "p", Prompt: "x", Schedule: "10m", SessionID: "s"})
	if err := m.Pause(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	paused := m.entries[e.ID].Paused
	m.mu.Unlock()
	if !paused {
		t.Error("expected paused")
	}
	if err := m.Resume(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	paused = m.entries[e.ID].Paused
	m.mu.Unlock()
	if paused {
		t.Error("expected not paused after resume")
	}
}

func TestManagerInterruptPolicyGated(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, MaxSchedules: 10, AllowInterrupt: false})
	m.config.Dir = dir
	ctx := t.Context()
	_ = m.Open(ctx, "")
	_, err := m.Create(ctx, CreateArgs{
		Title:           "i",
		Prompt:          "x",
		Schedule:        "10m",
		CollisionPolicy: CollisionPolicyInterrupt,
		SessionID:       "s",
	})
	if err == nil {
		t.Fatal("expected interrupt to be rejected when AllowInterrupt is false")
	}
}