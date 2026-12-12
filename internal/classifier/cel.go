package classifier

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"
)

func newEnvironment(s *source) (*cel.Env, error) {
	opts := []cel.EnvOption{
		cel.ParserExpressionSizeLimit(8192), cel.ParserRecursionLimit(64),
		cel.EagerlyValidateDeclarations(true), cel.ExtendedValidations(),
		ext.Strings(ext.StringsValidateFormatCalls(true), ext.StringsMaxPrecision(512)),
		ext.NativeTypes(ext.ParseStructTags(true), reflect.TypeOf(celTorrent{}), reflect.TypeOf(celFile{}), reflect.TypeOf(celResult{})),
		cel.Variable("torrent", cel.ObjectType("classifier.celTorrent")),
		cel.Variable("result", cel.ObjectType("classifier.celResult")),
	}
	for name, n := range map[string]int64{"kb": 1000, "mb": 1000000, "gb": 1000000000, "kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30} {
		opts = append(opts, cel.Constant(name, cel.IntType, types.Int(n)))
	}
	for name, values := range map[string][]string{"contentType": contentTypes, "fileType": fileTypes} {
		for i, value := range values {
			opts = append(opts, cel.Constant(name+"."+value, cel.IntType, types.Int(i)))
		}
	}
	opts = append(opts, cel.Constant("contentType.other", cel.IntType, types.Int(0)))
	for name, words := range s.Keywords {
		if !identifier.MatchString(name) {
			return nil, fmt.Errorf("invalid keyword group %q", name)
		}
		re, err := keywordPattern(words)
		if err != nil {
			return nil, fmt.Errorf("keywords.%s: %w", name, err)
		}
		opts = append(opts, cel.Constant("keywords."+name, cel.StringType, types.String(re.String())))
	}
	for name, extensions := range s.Extensions {
		if !identifier.MatchString(name) {
			return nil, fmt.Errorf("invalid extension group %q", name)
		}
		opts = append(opts, cel.Constant("extensions."+name, cel.ListType(cel.StringType), types.NewStringList(types.DefaultTypeAdapter, extensions)))
	}
	for name := range s.Flags {
		if _, ok := s.FlagDefinitions[name]; !ok {
			return nil, fmt.Errorf("undefined flag %q", name)
		}
	}
	for name, kind := range s.FlagDefinitions {
		if !identifier.MatchString(name) {
			return nil, fmt.Errorf("invalid flag name %q", name)
		}
		raw, ok := s.Flags[name]
		if !ok {
			return nil, fmt.Errorf("missing flag %q", name)
		}
		tp, value, err := flagValue(kind, raw)
		if err != nil {
			return nil, fmt.Errorf("flags.%s: %w", name, err)
		}
		s.Flags[name] = value
		opts = append(opts, cel.Variable("flags."+name, tp))
	}
	param := cel.TypeParamType("T")
	for _, name := range []string{"min", "max", "sum", "isSorted", "indexOf", "lastIndexOf"} {
		args := []*cel.Type{cel.ListType(param)}
		result := param
		if name == "isSorted" {
			result = cel.BoolType
		}
		if name == "indexOf" || name == "lastIndexOf" {
			args = append(args, param)
			result = cel.IntType
		}
		opts = append(opts, cel.Function(name, cel.MemberOverload("workflow_list_"+name, args, result, cel.FunctionBinding(func(args ...ref.Val) ref.Val { return listOp(name, args) }))))
	}
	return cel.NewEnv(opts...)
}

func flagValue(kind string, v any) (*cel.Type, any, error) {
	switch kind {
	case "bool":
		if b, ok := v.(bool); ok {
			return cel.BoolType, b, nil
		}
	case "int":
		switch n := v.(type) {
		case int:
			return cel.IntType, int64(n), nil
		case int64:
			return cel.IntType, n, nil
		case float64:
			if n > -(1<<53) && n < 1<<53 && float64(int64(n)) == n {
				return cel.IntType, int64(n), nil
			}
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return cel.IntType, i, nil
			}
		}
	case "string":
		if s, ok := v.(string); ok {
			return cel.StringType, s, nil
		}
	case "string_list", "content_type_list":
		items, err := stringsOf(v, false)
		if err != nil {
			return nil, nil, err
		}
		if kind == "string_list" {
			return cel.ListType(cel.StringType), items, nil
		}
		for _, s := range items {
			if !slices.Contains(contentTypes, s) && s != "other" {
				return nil, nil, fmt.Errorf("unknown content type %q", s)
			}
		}
		return cel.ListType(cel.IntType), items, nil
	}
	return nil, nil, fmt.Errorf("expected flag type %q", kind)
}

func stringsOf(raw any, single bool) ([]string, error) {
	switch v := raw.(type) {
	case string:
		if single {
			return []string{v}, nil
		}
	case []string:
		return slices.Clone(v), nil
	case []any:
		result := make([]string, 0, len(v))
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, errors.New("expected strings")
			}
			result = append(result, s)
		}
		return result, nil
	}
	return nil, errors.New("expected a list of strings")
}

func listOp(op string, args []ref.Val) ref.Val {
	list, ok := args[0].(traits.Lister)
	if !ok {
		return types.NewErr("expected list")
	}
	n := int(list.Size().(types.Int))
	if op == "indexOf" || op == "lastIndexOf" {
		for i := 0; i < n; i++ {
			j := i
			if op == "lastIndexOf" {
				j = n - 1 - i
			}
			if list.Get(types.Int(j)).Equal(args[1]) == types.True {
				return types.Int(j)
			}
		}
		return types.Int(-1)
	}
	if n == 0 {
		switch op {
		case "sum":
			return types.Int(0)
		case "isSorted":
			return types.True
		default:
			return types.NewErr("%s on empty list", op)
		}
	}
	acc := list.Get(types.Int(0))
	if op == "sum" {
		switch acc.(type) {
		case types.Int, types.Uint, types.Double, types.Duration:
		default:
			return types.NewErr("sum requires a numeric or duration list")
		}
	}
	for i := 1; i < n; i++ {
		next := list.Get(types.Int(i))
		if op == "sum" {
			a, ok := acc.(traits.Adder)
			if !ok || next.Type() != acc.Type() {
				return types.NewErr("incompatible summands")
			}
			acc = a.Add(next)
			if types.IsError(acc) {
				return acc
			}
			continue
		}
		a, ok := acc.(traits.Comparer)
		if !ok {
			return types.NewErr("expected comparable values")
		}
		order := a.Compare(next)
		if types.IsError(order) {
			return order
		}
		if op == "isSorted" {
			if order == types.Int(1) {
				return types.False
			}
			acc = next
		} else if op == "min" && order == types.Int(1) || op == "max" && order == types.Int(-1) {
			acc = next
		}
	}
	if op == "isSorted" {
		return types.True
	}
	return acc
}

type condition func(*execution) (bool, error)

func (c *compiler) condition(raw any, depth int) (condition, error) {
	if depth > 48 {
		return nil, errors.New("classifier condition nesting limit exceeded")
	}
	c.nodes++
	if c.nodes > 4096 {
		return nil, errors.New("too many classifier actions and conditions")
	}
	switch v := raw.(type) {
	case bool:
		return func(*execution) (bool, error) { return v, nil }, nil
	case string:
		if len(v) > 8192 {
			return nil, errors.New("expression exceeds 8192 bytes")
		}
		tree, issues := c.env.Compile(v)
		if issues.Err() != nil {
			return nil, issues.Err()
		}
		if !tree.OutputType().IsExactType(cel.BoolType) {
			return nil, errors.New("CEL condition must return bool")
		}
		prg, err := c.env.Program(tree, cel.CostLimit(2_000_000), cel.InterruptCheckFrequency(64))
		if err != nil {
			return nil, err
		}
		return func(r *execution) (bool, error) {
			if r.vars == nil {
				fields, err := c.p.torrentFields(r.t)
				if err != nil {
					return false, err
				}
				r.vars = map[string]any{"torrent": fields}
				for name, val := range r.flags {
					if c.p.source.FlagDefinitions[name] == "content_type_list" {
						items := val.([]string)
						nums := make([]int64, len(items))
						for i, s := range items {
							nums[i] = typeNumber(s)
						}
						val = nums
					}
					r.vars["flags."+name] = val
				}
			}
			r.vars["result"] = r.resultFields()
			value, details, err := prg.ContextEval(r.ctx, r.vars)
			if err != nil {
				return false, err
			}
			if cost := details.ActualCost(); cost != nil {
				r.cost += *cost
			}
			if r.cost > 5_000_000 {
				return false, errors.New("workflow CEL cost exceeded")
			}
			return value == types.True, nil
		}, nil
	case map[string]any:
		if len(v) != 1 {
			break
		}
		for op, child := range v {
			switch op {
			case "expression":
				if _, ok := child.(string); !ok {
					return nil, errors.New("expected CEL expression")
				}
				return c.condition(child, depth+1)
			case "not":
				cond, err := c.condition(child, depth+1)
				if err != nil {
					return nil, err
				}
				return func(r *execution) (bool, error) { b, err := cond(r); return !b, err }, nil
			case "and", "or":
				items, ok := child.([]any)
				if !ok {
					items = []any{child}
				}
				conds := make([]condition, len(items))
				for i, item := range items {
					cond, err := c.condition(item, depth+1)
					if err != nil {
						return nil, fmt.Errorf("%s[%d]: %w", op, i, err)
					}
					conds[i] = cond
				}
				return func(r *execution) (bool, error) {
					for _, check := range conds {
						b, err := check(r)
						if err != nil || b == (op == "or") {
							return b, err
						}
					}
					return op == "and", nil
				}, nil
			}
		}
	}
	return nil, errors.New("invalid classifier condition")
}
