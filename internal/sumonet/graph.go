package sumonet

// EdgeGraph returns normal edges and their successor lists from connections.
func (n *Network) EdgeGraph() ([]*Edge, map[string]int, [][]int) {
	edges := n.NormalEdges()
	index := make(map[string]int, len(edges))
	for i, e := range edges {
		index[e.ID] = i
	}
	adj := make([][]int, len(edges))
	seen := make(map[[2]int]bool)
	for _, c := range n.Connections {
		a, ok1 := index[c.From]
		b, ok2 := index[c.To]
		if !ok1 || !ok2 || seen[[2]int{a, b}] {
			continue
		}
		seen[[2]int{a, b}] = true
		adj[a] = append(adj[a], b)
	}
	return edges, index, adj
}

// Reachability classifies edges against the largest strongly connected
// component: forward[i] is true when edge i can be reached from it, and
// backward[i] when edge i can reach it.
func Reachability(adj [][]int) (main []bool, forward, backward []bool) {
	comp := SCC(adj)
	sizes := map[int]int{}
	for _, c := range comp {
		sizes[c]++
	}
	best, bestSize := -1, 0
	for c, s := range sizes {
		if s > bestSize || (s == bestSize && c < best) {
			best, bestSize = c, s
		}
	}
	n := len(adj)
	main = make([]bool, n)
	for i, c := range comp {
		main[i] = c == best
	}
	rev := make([][]int, n)
	for a, succ := range adj {
		for _, b := range succ {
			rev[b] = append(rev[b], a)
		}
	}
	bfs := func(g [][]int) []bool {
		seen := make([]bool, n)
		var queue []int
		for i := range main {
			if main[i] {
				seen[i] = true
				queue = append(queue, i)
			}
		}
		for len(queue) > 0 {
			v := queue[0]
			queue = queue[1:]
			for _, w := range g[v] {
				if !seen[w] {
					seen[w] = true
					queue = append(queue, w)
				}
			}
		}
		return seen
	}
	return main, bfs(adj), bfs(rev)
}

// SCC returns the strongly connected component of each node (iterative Tarjan).
func SCC(adj [][]int) []int {
	n := len(adj)
	index, low, comp := make([]int, n), make([]int, n), make([]int, n)
	onStack := make([]bool, n)
	for i := range index {
		index[i], comp[i] = -1, -1
	}
	var stack []int
	next, ncomp := 0, 0
	type frame struct{ v, i int }
	for s := range n {
		if index[s] >= 0 {
			continue
		}
		call := []frame{{s, 0}}
		index[s], low[s] = next, next
		next++
		stack = append(stack, s)
		onStack[s] = true
		for len(call) > 0 {
			f := &call[len(call)-1]
			if f.i < len(adj[f.v]) {
				w := adj[f.v][f.i]
				f.i++
				if index[w] < 0 {
					index[w], low[w] = next, next
					next++
					stack = append(stack, w)
					onStack[w] = true
					call = append(call, frame{w, 0})
				} else if onStack[w] && index[w] < low[f.v] {
					low[f.v] = index[w]
				}
				continue
			}
			v := f.v
			call = call[:len(call)-1]
			if len(call) > 0 {
				p := call[len(call)-1].v
				if low[v] < low[p] {
					low[p] = low[v]
				}
			}
			if low[v] == index[v] {
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[w] = false
					comp[w] = ncomp
					if w == v {
						break
					}
				}
				ncomp++
			}
		}
	}
	return comp
}
