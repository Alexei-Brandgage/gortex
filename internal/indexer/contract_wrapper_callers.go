package indexer

import (
	"cmp"
	"maps"
	"slices"

	"github.com/zzet/gortex/internal/graph"
)

// contractWrapperGraph is the read surface the HTTP wrapper walk
// (contracts.WrapperCallerContracts) gets inside an enrichment round. Node
// and file-node lookups go through the evidence facade's recorded doors;
// the incoming call edges of the wrapper symbols, which the facade's
// scratch store never holds, are read from the selected core and recorded
// as a callers read so a re-check can ask them again.
type contractWrapperGraph struct {
	e *contractFollowupEvidence
}

func (g contractWrapperGraph) GetInEdgesByNodeIDs(ids []string) map[string][]*graph.Edge {
	e := g.e
	asked := slices.Clone(ids)
	slices.Sort(asked)
	asked = slices.Compact(asked)
	e.ledger.key("calls:", asked...)
	answer, err := e.callerEdges(asked)
	if err != nil {
		e.fail(err)
		return nil
	}
	// The answer depends on the caller files as well as on the wrapper
	// files: an apply of either rewrites the edges.
	var owners []string
	for _, edge := range answer.Edges {
		for _, id := range []string{edge.From, edge.To} {
			if path := graph.IDFile(id); path != "" {
				owners = append(owners, path)
			}
		}
	}
	e.ledger.read(contractReadCallers, asked, answer, owners...)
	out := make(map[string][]*graph.Edge, len(asked))
	for _, edge := range answer.Edges {
		out[edge.To] = append(out[edge.To], edge)
	}
	return out
}

func (g contractWrapperGraph) GetNodesByIDs(ids []string) map[string]*graph.Node {
	return g.e.GetNodesByIDs(ids)
}

func (g contractWrapperGraph) GetFileNodesByPaths(paths []string) map[string][]*graph.Node {
	return g.e.GetFileNodesByPaths(paths)
}

// callerEdges is the callers read: the selected core's incoming call edges
// of ids, detached and in a stable order. It imports nothing into scratch.
func (e *contractFollowupEvidence) callerEdges(ids []string) (contractFileAnswer, error) {
	if e.core == nil || len(ids) == 0 {
		return contractFileAnswer{}, nil
	}
	if err := e.ctx.Err(); err != nil {
		return contractFileAnswer{}, err
	}
	defer e.guard.enter()()
	incoming := e.core.GetInEdgesByNodeIDs(ids)
	var edges []*graph.Edge
	for _, id := range ids {
		for _, edge := range incoming[id] {
			if edge == nil || edge.Kind != graph.EdgeCalls || edge.From == "" {
				continue
			}
			detached := *edge
			detached.Meta = maps.Clone(edge.Meta)
			edges = append(edges, &detached)
		}
	}
	slices.SortFunc(edges, func(a, b *graph.Edge) int {
		return cmp.Or(cmp.Compare(a.To, b.To), cmp.Compare(a.From, b.From), cmp.Compare(a.Line, b.Line))
	})
	return contractFileAnswer{Edges: edges}, nil
}
