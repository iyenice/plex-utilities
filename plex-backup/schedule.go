package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf16"
)

// ---------- scheduled task ----------

var dayCodes = map[string]string{
	"1": "MON", "2": "TUE", "3": "WED", "4": "THU", "5": "FRI", "6": "SAT", "7": "SUN",
	"mon": "MON", "tue": "TUE", "wed": "WED", "thu": "THU", "fri": "FRI", "sat": "SAT", "sun": "SUN",
	"monday": "MON", "tuesday": "TUE", "wednesday": "WED", "thursday": "THU",
	"friday": "FRI", "saturday": "SAT", "sunday": "SUN",
}

var dayNames = map[string]string{
	"MON": "Monday", "TUE": "Tuesday", "WED": "Wednesday", "THU": "Thursday",
	"FRI": "Friday", "SAT": "Saturday", "SUN": "Sunday",
}

func parseTime(s string) (string, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		if t, err = time.Parse("15.04", strings.TrimSpace(s)); err != nil {
			return "", errors.New("time must be HH:MM, 24-hour (example 04:00)")
		}
	}
	return t.Format("15:04"), nil
}

// taskArgs: the arguments the scheduled task passes to the exe.
func taskArgs(o options) string {
	dest := o.dest
	if strings.HasSuffix(dest, `\`) { // "E:\": a single backslash would escape the closing quote
		dest += `\`
	}
	c := fmt.Sprintf(`backup -dest "%s" -keep %d -notify`, dest, o.keep)
	if o.logs {
		c += " -logs"
	}
	if o.cache {
		c += " -cache"
	}
	return c
}

func xmlEsc(v string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(v))
	return b.String()
}

// startBoundary is the first moment the task may fire. It is never in the past:
// a past start combined with "run as soon as possible after a missed start"
// would make Windows run a backup right after the task is created.
func startBoundary(now time.Time, at string) string {
	d := now
	if hm, err := time.Parse("15:04", at); err == nil {
		today := time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
		if !today.After(now) {
			d = now.AddDate(0, 0, 1)
		}
	}
	return d.Format("2006-01-02") + "T" + at + ":00"
}

// normalPriority: tasks run at 7 (below normal, slow disk access) unless told
// otherwise, and Plex, started again by the backup, would keep that priority.
const normalPriority = "<Priority>4</Priority>"

// buildTaskXML: weekly task definition that catches up a missed run as soon as
// possible (StartWhenAvailable).
func buildTaskXML(exe, args, dayName, at string, now time.Time) string {
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Plex Backup - weekly backup</Description></RegistrationInfo>
  <Triggers>
    <CalendarTrigger>
      <StartBoundary>` + startBoundary(now, at) + `</StartBoundary>
      <Enabled>true</Enabled>
      <ScheduleByWeek><DaysOfWeek><` + dayName + ` /></DaysOfWeek><WeeksInterval>1</WeeksInterval></ScheduleByWeek>
    </CalendarTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT72H</ExecutionTimeLimit>
    ` + normalPriority + `
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>` + xmlEsc(exe) + `</Command><Arguments>` + xmlEsc(args) + `</Arguments></Exec>
  </Actions>
</Task>
`
}

func utf16File(text string) []byte {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 0, 2+len(u)*2)
	b = append(b, 0xFF, 0xFE)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

// createTask registers a weekly task. It first tries the XML form (with
// catch-up); if Windows rejects that, it falls back to a plain weekly task.
func createTask(name, exe, args, day, at string) (catchUp bool, err error) {
	f, err := os.CreateTemp("", "plexbackup-task-*.xml") // own name: two runs at once must not mix their tasks
	if err != nil {
		return false, err
	}
	f.Close()
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, utf16File(buildTaskXML(exe, args, dayNames[day], at, time.Now())), 0644); err != nil {
		return false, err
	}
	out, err := command("schtasks", "/Create", "/TN", name, "/XML", tmp, "/F").CombinedOutput()
	if err == nil {
		return true, nil
	}
	first := strings.TrimSpace(string(out))
	tr := `"` + exe + `" ` + args
	if len(tr) > 261 {
		return false, fmt.Errorf("could not create the task: %s", first)
	}
	out, err = command("schtasks", "/Create", "/TN", name, "/TR", tr,
		"/SC", "WEEKLY", "/D", day, "/ST", at, "/F").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("could not create the task: %v %s (first attempt: %s)", err, strings.TrimSpace(string(out)), first)
	}
	return false, nil
}

func deleteTask(name string) error {
	out, err := command("schtasks", "/Delete", "/TN", name, "/F").CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func doSchedule(o options) error {
	day, ok := dayCodes[strings.ToLower(strings.TrimSpace(o.day))]
	if !ok {
		return errors.New("day not understood (1=Mon ... 7=Sun)")
	}
	at, err := parseTime(o.at)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	catchUp, err := createTask(taskName, exe, taskArgs(o), day, at)
	if err != nil {
		return err
	}
	fmt.Printf("Weekly backup scheduled: every %s at %s (task name: %s)\n", dayNames[day], at, taskName)
	if catchUp {
		fmt.Println("If the computer is off at that time, the backup runs as soon as possible after it is back on.")
	} else {
		fmt.Println("WARNING: the task was created in basic mode; a run missed while the computer is off is skipped.")
	}
	fmt.Println("Note: the task runs while this Windows user is signed in. Do not move the exe or the backup folder.")
	return nil
}

func doUnschedule() error {
	if err := deleteTask(taskName); err != nil {
		return fmt.Errorf("could not remove the task (it may not exist): %v", err)
	}
	fmt.Println("Weekly backup task removed.")
	return nil
}
