// Package origin tells where a request on this computer comes from.
package origin

import (
	"os"
	"strconv"
	"strings"
)

// Program returns the file a process runs, or "" when that cannot be seen.
func Program(pid int32) string {
	exe, _ := os.Readlink("/proc/" + strconv.Itoa(int(pid)) + "/exe")
	return strings.TrimSuffix(exe, " (deleted)")
}

// Memo tells whether a process is the assistant or something it has started, such
// as a command in its shell. All of that stays in the control group of its
// service.
//
// This keeps a request of Memo from looking like one of the person. It is no wall:
// a program that wants to can leave the group. So nothing is ever approved because
// Memo did not ask for it.
func Memo(pid int32) bool {
	if strings.HasPrefix(Program(pid), "/usr/lib/memo/") {
		return true
	}
	group, err := os.ReadFile("/proc/" + strconv.Itoa(int(pid)) + "/cgroup")
	return err == nil && inMemo(string(group))
}

func inMemo(group string) bool {
	for line := range strings.Lines(group) {
		for part := range strings.SplitSeq(strings.TrimSpace(line), "/") {
			if part == "memo.slice" || part == "memo.service" {
				return true
			}
		}
	}
	return false
}
