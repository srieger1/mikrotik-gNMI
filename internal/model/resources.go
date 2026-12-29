package model

import (
	"sort"
	"strings"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

// Resources lists the REST resources a Get of paths reads, sorted. A change in
// any of them can change the answer. Monitor calls are left out: they are
// commands, not menus with records.
func (m *Model) Resources(paths []*pb.Path, typ pb.GetRequest_DataType) []string {
	if len(paths) == 0 {
		paths = []*pb.Path{{}}
	}
	seen := map[string]bool{}
	for _, req := range paths {
		for _, l := range m.leaves {
			if _, ok := match(l.elems, req); !ok || !typeAllows(l, typ) {
				continue
			}
			for _, r := range l.table.resources() {
				if r != "" && !strings.HasPrefix(r, "monitor:") {
					seen[r] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}
