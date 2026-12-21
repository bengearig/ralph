package domain

import (
	"cmp"
	"maps"
	"slices"
)

// Cycles returns the cycles of a dependency map: a shortest one through every
// node that is on a cycle, each listed once. A cycle holds its members in the
// direction of the dependencies, starting with the smallest, and the cycles are
// sorted.
func Cycles[K cmp.Ordered](deps map[K][]K) [][]K {
	var out [][]K
	for _, node := range slices.Sorted(maps.Keys(deps)) {
		cycle := shortestCycle(deps, node)
		if cycle == nil {
			continue
		}
		first := slices.Index(cycle, slices.Min(cycle))
		cycle = slices.Concat(cycle[first:], cycle[:first])
		if !slices.ContainsFunc(out, func(c []K) bool { return slices.Equal(c, cycle) }) {
			out = append(out, cycle)
		}
	}
	slices.SortFunc(out, slices.Compare[[]K])
	return out
}

// shortestCycle searches breadth-first from start for the way back to it, and
// returns nil when there is none.
func shortestCycle[K cmp.Ordered](deps map[K][]K, start K) []K {
	from := map[K]K{}
	queue := []K{start}
	for i := 0; i < len(queue); i++ {
		node := queue[i]
		for _, next := range slices.Sorted(slices.Values(deps[node])) {
			if next == start {
				path := []K{node}
				for node != start {
					node = from[node]
					path = append(path, node)
				}
				slices.Reverse(path)
				return path
			}
			if _, seen := from[next]; !seen {
				from[next] = node
				queue = append(queue, next)
			}
		}
	}
	return nil
}
