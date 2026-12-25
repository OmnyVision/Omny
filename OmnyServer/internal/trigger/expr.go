package trigger

import "omny.dev/server/internal/trigger/expression"

type (
	Node         = expression.Node
	FuncNode     = expression.FuncNode
	DataProvider = expression.DataProvider
	NumLit       = expression.NumLit
	BinaryOp     = expression.BinaryOp
	LogicalOp    = expression.LogicalOp
	UnaryOp      = expression.UnaryOp
)

func Parse(s string) (Node, error)   { return expression.Parse(s) }
func CollectFuncs(n Node) []FuncNode { return expression.CollectFuncs(n) }
