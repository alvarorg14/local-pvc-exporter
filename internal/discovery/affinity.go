package discovery

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
)

type nodeSelectorTerm struct {
	labels labels.Selector
	fields fields.Selector
}

type nodeSelector []nodeSelectorTerm

func parseNodeSelector(required *corev1.NodeSelector) (nodeSelector, error) {
	if required == nil || len(required.NodeSelectorTerms) == 0 {
		return nil, fmt.Errorf("required node affinity must contain at least one selector term")
	}
	var selector nodeSelector
	for i, term := range required.NodeSelectorTerms {
		if len(term.MatchExpressions) == 0 && len(term.MatchFields) == 0 {
			continue // An empty term matches no nodes.
		}
		labelSelector := labels.NewSelector()
		for j, expr := range term.MatchExpressions {
			requirement, err := labelRequirement(expr)
			if err != nil {
				return nil, fmt.Errorf("term %d matchExpressions[%d]: %w", i, j, err)
			}
			labelSelector = labelSelector.Add(*requirement)
		}
		var fieldSelectors []fields.Selector
		for j, expr := range term.MatchFields {
			requirement, err := fieldRequirement(expr)
			if err != nil {
				return nil, fmt.Errorf("term %d matchFields[%d]: %w", i, j, err)
			}
			fieldSelectors = append(fieldSelectors, requirement)
		}
		selector = append(selector, nodeSelectorTerm{labelSelector, fields.AndSelectors(fieldSelectors...)})
	}
	return selector, nil
}

func (s nodeSelector) matches(node *corev1.Node) bool {
	nodeLabels := labels.Set(node.Labels)
	nodeFields := fields.Set{metav1.ObjectNameField: node.Name}
	for _, term := range s {
		if term.labels.Matches(nodeLabels) && term.fields.Matches(nodeFields) {
			return true
		}
	}
	return false
}

func labelRequirement(expr corev1.NodeSelectorRequirement) (*labels.Requirement, error) {
	var op selection.Operator
	switch expr.Operator {
	case corev1.NodeSelectorOpIn:
		op = selection.In
	case corev1.NodeSelectorOpNotIn:
		op = selection.NotIn
	case corev1.NodeSelectorOpExists:
		op = selection.Exists
	case corev1.NodeSelectorOpDoesNotExist:
		op = selection.DoesNotExist
	case corev1.NodeSelectorOpGt:
		op = selection.GreaterThan
	case corev1.NodeSelectorOpLt:
		op = selection.LessThan
	default:
		return nil, fmt.Errorf("unsupported label operator %q", expr.Operator)
	}
	return labels.NewRequirement(expr.Key, op, expr.Values)
}

func fieldRequirement(expr corev1.NodeSelectorRequirement) (fields.Selector, error) {
	if expr.Key != metav1.ObjectNameField {
		return nil, fmt.Errorf("unsupported node field %q", expr.Key)
	}
	if len(expr.Values) != 1 {
		return nil, fmt.Errorf("node field %q requires exactly one value", expr.Key)
	}
	name := expr.Values[0]
	if reasons := validation.NameIsDNSSubdomain(name, false); len(reasons) > 0 {
		return nil, fmt.Errorf("invalid node name %q: %s", name, strings.Join(reasons, ", "))
	}
	switch expr.Operator {
	case corev1.NodeSelectorOpIn:
		return fields.OneTermEqualSelector(expr.Key, name), nil
	case corev1.NodeSelectorOpNotIn:
		return fields.OneTermNotEqualSelector(expr.Key, name), nil
	default:
		return nil, fmt.Errorf("unsupported field operator %q", expr.Operator)
	}
}
