package main

import (
	"encoding/json"
	"strings"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/cel"
	kroschema "github.com/kubernetes-sigs/kro/pkg/graph/schema"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/compiler"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/rgdadapter"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/runtime"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sjson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/apiserver/pkg/cel/openapi/resolver"
	"k8s.io/kube-openapi/pkg/validation/spec"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	input "github.com/crossplane-contrib/function-kro/input/v1alpha1"
)

// resourceGraphDefinition wraps our ResourceGraph input in a KRO
// ResourceGraphDefinition, so KRO's RGD adapter can use it as is. The
// schema block only has the XR's group, version, kind and scope. It has no
// SimpleSchema spec because we get the XR's OpenAPI schema from Crossplane
// instead.
func resourceGraphDefinition(rg *input.ResourceGraph, xr *unstructured.Unstructured) *v1alpha1.ResourceGraphDefinition {
	gvk := xr.GroupVersionKind()
	scope := v1alpha1.ResourceScopeNamespaced
	if xr.GetNamespace() == "" {
		scope = v1alpha1.ResourceScopeCluster
	}
	return &v1alpha1.ResourceGraphDefinition{
		Name: rg.GetName(),
		Spec: v1alpha1.ResourceGraphDefinitionSpec{
			Schema: &v1alpha1.Schema{
				Group:      gvk.Group,
				APIVersion: gvk.Version,
				Kind:       gvk.Kind,
				Scope:      scope,
				Status:     rg.Status,
			},
			Resources: rg.Resources,
		},
	}
}

// newRuntime builds the KRO runtime for the input and XR. For a ResourceGraph,
// KRO translates the RGD into a graph and adds the XR to it as a def node named
// `schema`. A Graph has no `schema` node, so we add one the same way, which lets
// a Graph read the XR like a ResourceGraph does.
func newRuntime(rgd *v1alpha1.ResourceGraphDefinition, g *input.Graph, xr *unstructured.Unstructured, c rgdadapter.Compiler, opts ...runtime.Option) (*runtime.Runtime, error) {
	if g == nil {
		rt, _, err := rgdadapter.BuildRuntimeForInstance(rgd, xr, c, opts...)
		return rt, err
	}
	schemaNode, err := rgdadapter.InstanceSchemaNode(xr)
	if err != nil {
		return nil, err
	}
	graph := &v1alpha1.Graph{
		// KRO puts namespaced resources in the graph's namespace when their
		// template doesn't set one.
		Name:      xr.GetName(),
		Namespace: xr.GetNamespace(),
		Spec:      v1alpha1.GraphSpec{Nodes: append([]v1alpha1.Node{schemaNode}, g.Nodes...)},
	}
	// The XR's fields are data, so we tell KRO not to treat any ${...} in them
	// as CEL.
	prog, err := c.CompileWithOptions(graph, compiler.WithLiteralNode(rgdadapter.SchemaNodeID))
	if err != nil {
		return nil, err
	}
	return runtime.New(prog, graph, opts...), nil
}

// restMapperFor returns a REST mapper for every GVK the graph uses. A function
// can't ask the API server which kinds are namespaced, so we make some educated
// guesses here to include them in the REST mapper we'll give to KRO that it
// uses to fill in namespaces and to check templates later on.
//
// 1. Crossplane only lets a namespaced XR compose resources in its own
// namespace, so for a namespaced XR every kind is namespaced.
//
// 2. For a cluster-scoped XR, a kind is namespaced only if some template or
// external ref sets a namespace on it.
//
// Because we just infer the scope from the templates, and we don't know if the
// author has made a real mistake, KRO won't have the information it needs to
// do a real check. This loses some strict validation capabilities of KRO, but
// is a trade-off we accept for functions not having API server access.
//
// A kind that CEL computes isn't known until KRO renders it, so the mapper
// guesses its scope from the XR's: namespaced for a namespaced XR, and
// cluster-scoped otherwise. A template for a cluster-scoped XR can still set a
// namespace itself, which KRO keeps.
func restMapperFor(xr *unstructured.Unstructured, nodes []v1alpha1.Node) (meta.RESTMapper, error) {
	rm := meta.NewDefaultRESTMapper(nil)

	xrNamespaced := xr.GetNamespace() != ""
	xrScope := meta.RESTScopeRoot
	if xrNamespaced {
		xrScope = meta.RESTScopeNamespace
	}
	rm.Add(xr.GroupVersionKind(), xrScope)

	namespaced := map[schema.GroupVersionKind]bool{}
	err := walkNodes(nodes, "", func(path string, n *v1alpha1.Node) error {
		u, err := nodeObject(path, n)
		if err != nil || u == nil || dynamicGVK(u) {
			return err
		}
		gvk := u.GroupVersionKind()
		namespaced[gvk] = namespaced[gvk] || xrNamespaced || u.GetNamespace() != ""
		return nil
	})
	if err != nil {
		return nil, err
	}
	for gvk, ns := range namespaced {
		scope := meta.RESTScopeRoot
		if ns {
			scope = meta.RESTScopeNamespace
		}
		rm.Add(gvk, scope)
	}
	return &scopeGuessingMapper{RESTMapper: rm, scope: xrScope}, nil
}

// scopeGuessingMapper maps a kind it doesn't know to the scope we guess for
// kinds computed by CEL.
type scopeGuessingMapper struct {
	meta.RESTMapper

	scope meta.RESTScope
}

func (m *scopeGuessingMapper) RESTMapping(gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	mapping, err := m.RESTMapper.RESTMapping(gk, versions...)
	if !meta.IsNoMatchError(err) || len(versions) == 0 {
		return mapping, err
	}
	gvk := gk.WithVersion(versions[0])
	gvr, _ := meta.UnsafeGuessKindToResource(gvk)
	return &meta.RESTMapping{Resource: gvr, GroupVersionKind: gvk, Scope: m.scope}, nil
}

// walkNodes calls fn for every node, including the nodes of nested graphs. A
// node's path is its ID, prefixed with the IDs of the graphs it's nested in,
// like "backend/deployment". KRO identifies nested nodes the same way.
func walkNodes(nodes []v1alpha1.Node, prefix string, fn func(path string, n *v1alpha1.Node) error) error {
	for i := range nodes {
		n := &nodes[i]
		path := prefix + n.ID
		if err := fn(path, n); err != nil {
			return err
		}
		if n.Graph == nil {
			continue
		}
		sub := v1alpha1.GraphSpec{}
		// Decode it the way KRO does. Other decoders treat key case and
		// unknown keys differently, so we'd miss nodes that KRO runs.
		if err := yaml.UnmarshalStrict(n.Graph.Raw, &sub); err != nil {
			return errors.Wrapf(err, "cannot unmarshal graph %q", path)
		}
		if err := walkNodes(sub.Nodes, path+"/", fn); err != nil {
			return err
		}
	}
	return nil
}

// nodeObject returns the object a template, patch or external ref node is for,
// or nil for a def or graph node. For an external ref, it has only the
// apiVersion, kind and namespace.
func nodeObject(path string, n *v1alpha1.Node) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	var raw []byte
	switch {
	case n.Ref != nil:
		u.SetAPIVersion(n.Ref.APIVersion)
		u.SetKind(n.Ref.Kind)
		u.SetNamespace(n.Ref.Metadata.Namespace)
		return u, nil
	case n.Template != nil:
		raw = n.Template.Raw
	case n.Patch != nil:
		raw = n.Patch.Raw
	default:
		return nil, nil
	}
	if err := k8sjson.Unmarshal(raw, &u.Object); err != nil {
		return nil, errors.Wrapf(err, "cannot unmarshal resource id %q", path)
	}
	return u, nil
}

// dynamicGVK returns true if CEL computes the object's apiVersion or kind.
func dynamicGVK(u *unstructured.Unstructured) bool {
	return strings.Contains(u.GetAPIVersion(), "${") || strings.Contains(u.GetKind(), "${")
}

// newXRSchemaCompiler wraps c so CEL that reads the `schema` variable is
// checked against the XR's OpenAPI schema. Standalone KRO uses the RGD's
// SimpleSchema, which a composition function doesn't have; Crossplane sends
// the XR's OpenAPI schema instead. Pass the result to
// rgdadapter.BuildRuntimeForInstance.
//
// BuildRuntimeForInstance sets its own type for the `schema` node with
// compiler.WithNodeSchemaOverride. We append ours after its options, and the
// compiler keeps the last override for a node.
func newXRSchemaCompiler(c rgdadapter.Compiler, rgd *v1alpha1.ResourceGraphDefinition, xrSchema *spec.Schema) (rgdadapter.Compiler, error) {
	s, err := instanceSchemaForCEL(rgd, xrSchema)
	if err != nil {
		return nil, err
	}
	return &xrSchemaCompiler{Compiler: c, schema: s}, nil
}

type xrSchemaCompiler struct {
	rgdadapter.Compiler

	schema *spec.Schema
}

func (c *xrSchemaCompiler) CompileWithOptions(g *v1alpha1.Graph, opts ...compiler.CompileOption) (*compiler.Program, error) {
	// Use the XR's schema for schema.*, including the context property
	// RunFunction adds. Without it, CEL that reads schema.spec or
	// schema.context fails to compile.
	opts = append(opts, compiler.WithNodeSchemaOverride(rgdadapter.SchemaNodeID, c.schema))
	return c.Compiler.CompileWithOptions(g, opts...)
}

// instanceSchemaForCEL builds the type of the `schema` variable from the XR's
// schema, the way KRO's graph.InstanceSchemaForCEL builds it from the RGD's
// SimpleSchema. It drops status, because KRO doesn't let resources read the
// XR's status, and replaces metadata with KRO's standard ObjectMeta schema,
// without namespace for a cluster-scoped XR.
func instanceSchemaForCEL(rgd *v1alpha1.ResourceGraphDefinition, xrSchema *spec.Schema) (*spec.Schema, error) {
	out, err := copySchema(xrSchema)
	if err != nil {
		return nil, errors.Wrap(err, "cannot copy XR schema")
	}
	delete(out.Properties, "status")
	if out.Properties == nil {
		out.Properties = map[string]spec.Schema{}
	}
	out.Properties["metadata"] = kroschema.ObjectMetaSchema
	if rgd.Spec.Schema != nil && rgd.Spec.Schema.Scope == v1alpha1.ResourceScopeCluster {
		out.Properties["metadata"] = kroschema.NamespacelessObjectMetaSchema
	}
	return out, nil
}

// copySchema deep copies a schema. spec.Schema has no DeepCopy, so we
// round-trip it through JSON.
func copySchema(s *spec.Schema) (*spec.Schema, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	out := &spec.Schema{}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, err
	}
	return out, nil
}

// schemalessStatusResolver returns the XR's schema with status as an open
// object. KRO checks the ResourceGraph's status fields against the XR's
// schema. Standalone KRO generates the status schema from those same fields,
// so they always match, but an XRD's status schema is written by hand and
// might not. So we don't check status against the XRD.
type schemalessStatusResolver struct {
	resolver.SchemaResolver

	gvk schema.GroupVersionKind
}

func (r *schemalessStatusResolver) ResolveSchema(gvk schema.GroupVersionKind) (*spec.Schema, error) {
	s, err := r.SchemaResolver.ResolveSchema(gvk)
	if err != nil || s == nil || gvk != r.gvk {
		return s, err
	}
	out, err := copySchema(s)
	if err != nil {
		return nil, errors.Wrap(err, "cannot copy XR schema")
	}
	if out.Properties == nil {
		out.Properties = map[string]spec.Schema{}
	}
	status := spec.Schema{Type: []string{"object"}}
	status.AddExtension(cel.XKubernetesPreserveUnknownFields, true)
	out.Properties["status"] = status
	return out, nil
}
