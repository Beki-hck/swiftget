package bridge

import (
	"errors"
	"strings"
)

// Groups: downloads that belong together (a game's parts, a playlist, a batch
// list, the files of a grabbed page) show as one row with one progress bar.

func (a *App) groupIDs(name string) []string {
	var ids []string
	for _, v := range a.m.Snapshot().Downloads {
		if v.Set == name {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

// PauseGroup pauses every download of a group.
func (a *App) PauseGroup(name string) {
	for _, id := range a.groupIDs(name) {
		a.m.Pause(id)
	}
}

// ResumeGroup resumes every download of a group.
func (a *App) ResumeGroup(name string) {
	for _, id := range a.groupIDs(name) {
		a.m.Resume(id)
	}
}

// RemoveGroup takes a whole group off the list (deleteFiles also deletes its files).
func (a *App) RemoveGroup(name string, deleteFiles bool) {
	for _, id := range a.groupIDs(name) {
		a.m.Remove(id, deleteFiles)
	}
}

// RenameGroup gives a group another name.
func (a *App) RenameGroup(old, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("Give the group a name.")
	}
	a.m.RenameGroup(old, name)
	return nil
}

// SetGroup puts downloads in a group ("" = in no group).
func (a *App) SetGroup(ids []string, name string) { a.m.SetGroup(ids, strings.TrimSpace(name)) }

// OpenGroupFolder shows the folder of a group's first download.
func (a *App) OpenGroupFolder(name string) error {
	ids := a.groupIDs(name)
	if len(ids) == 0 {
		return errors.New("That group is not in the list any more.")
	}
	return a.OpenFolder(ids[len(ids)-1])
}
