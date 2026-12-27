package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each kind of record keeps one contract: a list gives the records it can
// read and an error that names the others, a file whose name is no record's
// is left out, and a delete tells whether there was a record.
func TestRecordFolders(t *testing.T) {
	ids := func(n int, id func(int) string) []string {
		var out []string
		for i := range n {
			out = append(out, id(i))
		}
		return out
	}
	for _, tt := range []struct {
		name, dir string
		save      func(s *Store, id string) error
		list      func(s *Store) ([]string, error)
		remove    func(s *Store, id string) (bool, error)
	}{
		{
			"box", "boxes",
			func(s *Store, id string) error { return s.SaveBox(BoxMeta{Box: id}) },
			func(s *Store) ([]string, error) {
				l, err := s.ListBoxes()
				return ids(len(l), func(i int) string { return l[i].Box }), err
			},
			(*Store).DeleteBox,
		},
		{
			"job", "jobs",
			func(s *Store, id string) error { return s.SaveJob(ManagedJob{ID: id}) },
			func(s *Store) ([]string, error) {
				l, err := s.Jobs()
				return ids(len(l), func(i int) string { return l[i].ID }), err
			},
			(*Store).DeleteJob,
		},
		{
			"schedule", "schedules",
			func(s *Store, id string) error { return s.SaveSchedule(Schedule{ID: id}) },
			func(s *Store) ([]string, error) {
				l, err := s.Schedules()
				return ids(len(l), func(i int) string { return l[i].ID }), err
			},
			(*Store).DeleteSchedule,
		},
		{
			"task", "tasks/tool-a",
			func(s *Store, id string) error { return s.SaveTask(Task{Source: "tool-a", ID: id}) },
			func(s *Store) ([]string, error) {
				l, err := s.Tasks()
				return ids(len(l), func(i int) string { return l[i].ID }), err
			},
			func(s *Store, id string) (bool, error) { return s.DeleteTask("tool-a", id) },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Store{Dir: t.TempDir()}
			if l, err := tt.list(s); err != nil || len(l) != 0 {
				t.Errorf("list with no folder = %v, %v; want none", l, err)
			}
			for _, id := range []string{"rec-c", "rec-a"} {
				if err := tt.save(s, id); err != nil {
					t.Fatal(err)
				}
			}
			for name, text := range map[string]string{"rec-b.json": "{", "-x.json": "{}", "notes.txt": "{"} {
				if err := os.WriteFile(filepath.Join(s.Dir, tt.dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			l, err := tt.list(s)
			if want := []string{"rec-a", "rec-c"}; !slices.Equal(l, want) {
				t.Errorf("list = %v, want %v", l, want)
			}
			if err == nil || !strings.Contains(err.Error(), "rec-b.json") {
				t.Errorf("list error = %v, want one that names rec-b.json", err)
			}
			for _, want := range []bool{true, false} {
				if ok, err := tt.remove(s, "rec-a"); err != nil || ok != want {
					t.Errorf("delete = %v, %v; want %v", ok, err, want)
				}
			}
			if err := tt.save(s, "../x"); err == nil {
				t.Error("save took a name that leaves the folder")
			}
		})
	}
}
