package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ---------- DRIVE CHECK ----------

func loadMap(dest string) (*DriveMap, error) {
	b, err := os.ReadFile(filepath.Join(dest, "DriveMap.json"))
	if err != nil {
		return nil, fmt.Errorf("cannot read DriveMap.json in %s: take a backup first", dest)
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var m DriveMap
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// checkDrives returns the number of problems. With fix=true it moves drives
// whose letter changed back to their old letter.
func checkDrives(dest string, fix bool) (int, error) {
	m, err := loadMap(dest)
	if err != nil {
		return 0, err
	}
	fmt.Printf("Backup from: %s - %s\n\n", m.ComputerName, m.Created)

	sysDrive := strings.ToUpper(os.Getenv("SystemDrive"))
	seen := map[string]bool{}
	var letters []string
	add := func(l string) {
		l = strings.ToUpper(l)
		if !seen[l] {
			seen[l] = true
			letters = append(letters, l)
		}
	}
	if len(m.Libraries) > 0 {
		for _, l := range m.Libraries {
			if len(l.Path) >= 2 && l.Path[1] == ':' {
				add(l.Path[:2])
			}
		}
	} else {
		fmt.Println("WARNING: the backup has no library paths; checking every drive except the system drive.")
		for _, d := range m.Drives {
			if !strings.EqualFold(d.Letter, sysDrive) {
				add(d.Letter)
			}
		}
	}
	sort.Strings(letters)

	problems := 0
	for _, letter := range letters {
		old := findDrive(m.Drives, letter)
		if old == nil {
			fmt.Printf("[?]  %s  no record of this drive in the backup; only the folders will be checked.\n", letter)
			continue
		}
		now := listDrivesFn()
		at := findDrive(now, letter)
		desc := fmt.Sprintf("%s  (label: '%s', serial: %s, %.1f GB)", letter, old.Label, old.Serial, old.SizeGB)

		if old.Type == "Network" {
			if at != nil && strings.EqualFold(at.UNC, old.UNC) {
				fmt.Printf("[OK] %s -> %s\n", letter, old.UNC)
			} else {
				problems++
				fmt.Printf("[X]  %s  network drive is not connected, or is connected to a different share.\n", letter)
				fmt.Printf("       To fix:  net use %s \"%s\" /persistent:yes\n", letter, old.UNC)
			}
			continue
		}

		if at != nil && old.Serial != "" && at.Serial == old.Serial {
			fmt.Println("[OK]", desc)
			continue
		}
		var found *Drive
		matches := 0
		if old.Serial != "" {
			for i := range now {
				if now[i].Serial == old.Serial && now[i].Type == "Local" {
					matches++
					if found == nil {
						found = &now[i]
					}
				}
			}
		}
		if matches > 1 {
			problems++
			fmt.Printf("[X]  %s -> %d drives have this serial number (a cloned drive?). Plex Backup cannot tell them apart; set the letter in Disk Management.\n", desc, matches)
			continue
		}
		if found == nil {
			problems++
			fmt.Printf("[X]  %s -> drive not found on this computer (not attached?)\n", desc)
			for _, d := range now {
				if old.Label != "" && d.Label == old.Label {
					fmt.Printf("       A drive with the same label exists: %s (different serial: %s). It may have been reformatted, or it is another drive.\n", d.Letter, d.Serial)
				}
			}
			continue
		}
		fmt.Printf("[!]  %s -> currently at %s\n", desc, found.Letter)
		if !fix {
			problems++
			fmt.Println("       Use \"Fix drive letters\" to correct this.")
			continue
		}
		if at != nil {
			problems++
			fmt.Printf("       Letter %s is in use by another drive ('%s'). Move that drive to another letter first.\n", letter, at.Label)
			continue
		}
		if strings.EqualFold(found.Letter, sysDrive) || strings.EqualFold(letter, sysDrive) {
			problems++
			fmt.Println("       The Windows system drive is never changed. Set the letter in Disk Management if needed.")
			continue
		}
		if err := changeLetterFn(found.Letter, letter); err != nil {
			problems++
			fmt.Println("       Could not fix:", err)
		} else if d := findDrive(listDrivesFn(), letter); d == nil || d.Serial != old.Serial {
			problems++
			fmt.Printf("       Windows reported success, but %s does not show the expected drive. Check Disk Management.\n", letter)
		} else {
			fmt.Printf("       Fixed: %s -> %s (checked)\n", found.Letter, letter)
		}
	}

	if len(m.Libraries) > 0 {
		fmt.Println("\nLibrary folders:")
		for _, l := range m.Libraries {
			if existsFn(l.Path) {
				fmt.Printf("[OK] %s: %s\n", l.Library, l.Path)
			} else {
				problems++
				fmt.Printf("[X]  %s: %s -> not reachable\n", l.Library, l.Path)
			}
		}
	}
	fmt.Println()
	if problems > 0 {
		fmt.Printf("%d PROBLEM(S) FOUND. Do not start Plex until they are resolved.\n", problems)
	} else {
		fmt.Println("All drives and folders match.")
	}
	return problems, nil
}
