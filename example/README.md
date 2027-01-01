# `function-kro` Examples

These examples demonstrate the key capabilities of `function-kro`, from basic resource
dependencies through conditional creation, readiness checks, external references,
collections, field omission, core Kubernetes resources, composing a Kubernetes application, reading the function context, setting custom conditions, collection size limits, and kro's Graph API.

## Pre-Requisites

Create a Kubernetes cluster, e.g. with `kind`:
```shell
kind create cluster
```

Install Crossplane:
```shell
helm repo add crossplane-stable https://charts.crossplane.io/stable
helm repo update

helm install crossplane --namespace crossplane-system --create-namespace crossplane-stable/crossplane --set args='{"--debug","--circuit-breaker-burst=500.0", "--circuit-breaker-refill-rate=5.0", "--circuit-breaker-cooldown=1m"}'
```

### Install Extensions

Install the required functions and providers:
```shell
kubectl apply -f drc.yaml
kubectl apply -f extensions.yaml
```

The DeploymentRuntimeConfig (`drc.yaml`) enables debug logging, the alpha `omit()` CEL
function (`--feature-gates=CELOmitFunction=true`), and a low collection size limit
(`--rgd-max-collection-size=5`) for the collection limits example.

Wait for the functions and providers to be installed and healthy:
```shell
kubectl get pkg
```

### Configure AWS Credentials
```shell
AWS_PROFILE=default && echo -e "[default]\naws_access_key_id = $(aws configure get aws_access_key_id --profile $AWS_PROFILE)\naws_secret_access_key = $(aws configure get aws_secret_access_key --profile $AWS_PROFILE)" > aws-credentials.txt

kubectl create secret generic aws-secret -n crossplane-system --from-file=creds=./aws-credentials.txt
kubectl apply -f providerconfig.yaml
```

## Basic Example

This example demonstrates the fundamental dependency pattern and DAG approach of
function-kro. It creates a VPC with three subnets across availability zones and
a security group. Each resource depends on the VPC ID, showing how
`function-kro` resolves static expressions (from the XR spec) and dynamic
expressions (from composed resource status).

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f basic/xrd.yaml
kubectl apply -f basic/composition.yaml
```

Create a `NetworkingStack` instance:
```shell
kubectl apply -f basic/xr.yaml
```

Watch the composed resources being created and the status being updated:
```shell
crossplane resource trace -w networkingstack.example.crossplane.io/cool-network
```

We can see the aggregated networking info in the XR status, which includes the VPC ID,
subnet IDs, and security group ID:
```shell
kubectl get NetworkingStack/cool-network -o json | jq '.status.networkingInfo'
```

### Clean-up

Clean up all the resources when you are done:
```shell
kubectl delete -f basic/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f basic/composition.yaml
kubectl delete -f basic/xrd.yaml
```

## Conditionals Example

This example demonstrates conditional resource creation using `includeWhen`. A VPC and
private subnet are always created, but a public subnet and security group are only included
when their respective boolean flags are enabled in the XR spec (`enablePublicSubnet`,
`enableSecurityGroup`).

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f conditionals/xrd.yaml
kubectl apply -f conditionals/composition.yaml
```

Create a `NetworkingStack` instance:
```shell
kubectl apply -f conditionals/xr.yaml
```

Watch the composed resources being created and note that conditional resources are only
included when their flags are set to `true`:
```shell
crossplane resource trace -w networkingstack.conditionals.example.crossplane.io/cool-network
```

We can see the status reflects which resources were actually created:
```shell
kubectl get networkingstack.conditionals.example.crossplane.io/cool-network -o json | jq '.status.networkingInfo'
```

### Clean-up

```shell
kubectl delete -f conditionals/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f conditionals/composition.yaml
kubectl delete -f conditionals/xrd.yaml
```

## Readiness Example

This example demonstrates custom readiness conditions using `readyWhen`. Each resource
defines CEL expressions that determine when it is considered ready. For example, the VPC uses
safe field access (`?.` operator) to check that `status.atProvider.id` has a value, and the
security group checks for a `Ready=True` condition.

A resource isn't created until every resource it references is ready, even if the data it
reads already exists, so the subnet and security group wait for the VPC's `readyWhen`.

This example does not use `function-auto-ready` in its pipeline because we are
exclusively using `readyWhen` statements for each resource. Crossplane will
automatically detect that the parent XR is ready when all composed resources
have their ready state set to true in the function pipeline via the `readyWhen`
statements.

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f readiness/xrd.yaml
kubectl apply -f readiness/composition.yaml
```

Create a `NetworkingStack` instance:
```shell
kubectl apply -f readiness/xr.yaml
```

Watch the composed resources being created and observe how readiness propagates as each
resource satisfies its `readyWhen` conditions:
```shell
crossplane resource trace -w networkingstack.readiness.example.crossplane.io/cool-network
```

We can see the aggregated status once all resources are ready:
```shell
kubectl get networkingstack.readiness.example.crossplane.io/cool-network -o json | jq '.status.networkingInfo'
```

### Clean-up

```shell
kubectl delete -f readiness/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f readiness/composition.yaml
kubectl delete -f readiness/xrd.yaml
```

## External Reference Example

This example demonstrates two ways to reference existing resources using `externalRef`:

1. **Single external ref** — fetch one ConfigMap by name to provide platform configuration
   (region, CIDR block, environment)
2. **External collection ref** — select multiple ConfigMaps by label selector to aggregate
   notification subscriber data using CEL list functions (`size()`, `map()`, `exists()`).
   The label value itself uses a CEL expression (`${schema.metadata.name}`) so the
   selector dynamically matches ConfigMaps for the specific XR instance. A `matchExpressions`
   entry also leaves out subscribers that have paused their subscription.

The VPC, subnet, and security group source their configuration from the single external
ConfigMap. The XR status additionally surfaces aggregated data from all subscriber
ConfigMaps matched by label selector.

Create the `NetworkingStack` XRD, composition, and the external ConfigMaps:
```shell
kubectl apply -f externalref/xrd.yaml
kubectl apply -f externalref/composition.yaml
kubectl apply -f externalref/configmap.yaml
kubectl apply -f externalref/subscribers.yaml
```

Create a `NetworkingStack` instance:
```shell
kubectl apply -f externalref/xr.yaml
```

Watch the composed resources being created with configuration sourced from the external
ConfigMap:
```shell
crossplane resource trace -w networkingstack.externalref.example.crossplane.io/cool-network
```

We can see the platform configuration pulled from the single external ConfigMap:
```shell
kubectl get networkingstack.externalref.example.crossplane.io/cool-network -o json | jq '.status.platformConfig'
```

The notification data is aggregated from the external subscriber ConfigMaps matching the
`notification-channel: cool-network` label. The QA team's ConfigMap has that label too, but
its `subscription: paused` label excludes it. The `subscriberCount`, `teams`, and
`hasOncall` fields are computed using CEL list functions across the entire collection:
```shell
kubectl get networkingstack.externalref.example.crossplane.io/cool-network -o json | jq '.status.notifications'
```

This should show the aggregated subscriber data:
```json
{
  "hasOncall": true,
  "subscriberCount": "3",
  "teams": "dev, platform, security"
}
```

### Clean-up

```shell
kubectl delete -f externalref/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f externalref/subscribers.yaml
kubectl delete -f externalref/configmap.yaml
kubectl delete -f externalref/composition.yaml
kubectl delete -f externalref/xrd.yaml
```

## Collections Example

This example demonstrates iterating over array inputs using `forEach` to dynamically create
multiple resources. A single "subnets" resource definition with `forEach` iterates over an
array of availability zones from the XR spec, creating one subnet per entry. The status
uses `map()` to collect all subnet IDs into an array.

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f collections/xrd.yaml
kubectl apply -f collections/composition.yaml
```

Create a `NetworkingStack` instance:
```shell
kubectl apply -f collections/xr.yaml
```

Watch the composed resources being created and note that a subnet is created for each
availability zone in the input array:
```shell
crossplane resource trace -w networkingstack.collections.example.crossplane.io/cool-network
```

We can see the array of subnet IDs collected from all dynamically created subnets:
```shell
kubectl get networkingstack.collections.example.crossplane.io/cool-network -o json | jq '.status.networkingInfo'
```

### Clean-up

```shell
kubectl delete -f collections/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f collections/composition.yaml
kubectl delete -f collections/xrd.yaml
```

## Omit Example

This example demonstrates conditional field removal using `omit()`, an alpha CEL function
that removes a field from the desired state entirely rather than setting it to a zero value.
This distinction matters for Server-Side Apply (SSA) — when a field is absent from the
desired state, Crossplane does not claim ownership of it, allowing other controllers or
provider defaults to manage it independently.

The composition creates a VPC where `enableDnsHostnames` is controlled by the XR spec. When
the flag is false, `omit()` removes the field from the desired VPC instead of setting it to
`false`. When the flag is true, the field is present and set to `true`.

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f omit/xrd.yaml
kubectl apply -f omit/composition.yaml
```

Create a `NetworkingStack` instance with DNS hostnames disabled:
```shell
kubectl apply -f omit/xr.yaml
```

Watch the composed resources being created:
```shell
crossplane resource trace -w networkingstack.omit.example.crossplane.io/cool-network
```

We can inspect the composed VPC's `forProvider` spec and confirm that `enableDnsHostnames`
is absent — `omit()` removed it entirely rather than setting it to `false`:
```shell
kubectl get vpc.ec2.aws.m.upbound.io -l crossplane.io/composite=cool-network -o json | jq '.items[0].spec.forProvider'
```

Now patch the XR to enable DNS hostnames and stop the `omit()` function from
omitting this value on the composed VPC:
```shell
kubectl patch networkingstack.omit.example.crossplane.io/cool-network --type merge -p '{"spec":{"enableDnsHostnames":true}}'
```

Inspect the VPC again to see `enableDnsHostnames` appear in `forProvider`:
```shell
kubectl get vpc.ec2.aws.m.upbound.io -l crossplane.io/composite=cool-network -o json | jq '.items[0].spec.forProvider'
```
### Clean-up

```shell
kubectl delete -f omit/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f omit/composition.yaml
kubectl delete -f omit/xrd.yaml
```

## Core example

This example demonstrates support for core Kubernetes resources. A Secret is always
created both in Crossplane <2.2.0 without required_schemas capability and in Crossplane >2.2.0
where that capability is supported.

Create the `CoolSecret` XRD and composition:
```shell
kubectl apply -f core/xrd.yaml
kubectl apply -f core/composition.yaml
```

Create a `CoolSecret` instance:
```shell
kubectl apply -f core/xr.yaml
```

Watch the XR become ready when its composed resources satisfy their `readyWhen` conditions:
```shell
crossplane resource trace -w coolsecret.core.example.crossplane.io/cool-secret
```

### Clean-up

```shell
kubectl delete -f core/xr.yaml
kubectl get secret -l crossplane.io/composite=cool-secret
```

```shell
kubectl delete -f core/composition.yaml
kubectl delete -f core/xrd.yaml
```

## Kubernetes App Example

This example mirrors the [upstream Crossplane composition getting-started
guide](https://docs.crossplane.io/latest/get-started/get-started-with-composition/):
an `App` XR composes a native Kubernetes `Deployment` and `Service`, then
aggregates their observed state back into the XR status. It needs no cloud
provider or credentials.

It also exercises function-kro's handling of integer fields. `status.replicas` is
an `integer` read from the Deployment's observed `availableReplicas`. Crossplane
delivers every observed number to functions as a float64, so this field only
populates correctly because function-kro normalizes whole numbers back to
integers before evaluation.

Create the `App` XRD and composition:
```shell
kubectl apply -f app/xrd.yaml
kubectl apply -f app/composition.yaml
```

Create an `App` instance:
```shell
kubectl apply -f app/xr.yaml
```

Watch the `App` become ready once the Deployment and Service satisfy their
`readyWhen` conditions:
```shell
crossplane resource trace app.example.crossplane.io/my-app --watch
```

Once the Deployment has rolled out, confirm both aggregated status fields are
populated: `replicas` equals the Deployment's available replica count (`2`) and
`address` holds the Service's cluster IP:
```shell
kubectl get app.example.crossplane.io/my-app -o json | jq '.status | {replicas, address}'
```

### Clean-up

```shell
kubectl delete -f app/xr.yaml
kubectl get deployment,service -l crossplane.io/composite=my-app
```

```shell
kubectl delete -f app/composition.yaml
kubectl delete -f app/xrd.yaml
```

## Context Example

This example demonstrates reading the function context from CEL. Platform teams
often keep defaults that every app in an environment shares, such as the
environment name, log level, and replica count, in an EnvironmentConfig. The
first pipeline step, `function-environment-configs`, reads the
`platform-defaults` EnvironmentConfig and writes its data to the context key
`apiextensions.crossplane.io/environment`. The `kro-run` step then composes an
app's Deployment and a ConfigMap of its settings from those values, for example
`${schema.context["apiextensions.crossplane.io/environment"].replicas}`. Keys
that contain dots or slashes need this bracket syntax.

If the context key's whole value is null, the resources that read it are held
back until the key has a value. A null value nested under the key, such as
`logLevel: null`, is rendered as `null` into the composed resource.

Create the `App` XRD and composition, and the `platform-defaults` EnvironmentConfig:
```shell
kubectl apply -f context/xrd.yaml
kubectl apply -f context/composition.yaml
kubectl apply -f context/environmentconfig.yaml
```

Create an `App` instance:
```shell
kubectl apply -f context/xr.yaml
```

Watch the `App` become ready once the Deployment and ConfigMap satisfy their
`readyWhen` conditions:
```shell
crossplane resource trace -w app.context.example.crossplane.io/my-app
```

Confirm the Deployment runs the replica count from the EnvironmentConfig (`2`):
```shell
kubectl get deployment -l crossplane.io/composite=my-app -o json | jq '.items[0].spec.replicas'
```

Confirm the app's running containers see the environment name (`production`)
and log level (`info`) from the EnvironmentConfig:
```shell
kubectl exec deploy/$(kubectl get deployment -l crossplane.io/composite=my-app -o jsonpath='{.items[0].metadata.name}') -- env | grep -E 'ENVIRONMENT|LOG_LEVEL'
```

### Clean-up

```shell
kubectl delete -f context/xr.yaml
kubectl get deployment,configmap -l crossplane.io/composite=my-app
```

```shell
kubectl delete -f context/environmentconfig.yaml
kubectl delete -f context/composition.yaml
kubectl delete -f context/xrd.yaml
```

## Conditions Example

This example demonstrates setting custom conditions on the XR. An `App` XR
composes a native Kubernetes `Deployment` and `Service`, and the ResourceGraph's
`status.conditions` declares three conditions with `runtime.newCondition`:

- `DeploymentAvailable` is `True` once the Deployment reports it's available,
  with a message counting its available replicas.
- `ServiceAddressAssigned` reads the Service's cluster IP. A condition that reads
  data that doesn't exist yet is left off the XR, so this one appears once the
  Service has an IP.
- `AllResourcesReady` reads `runtime.condition(schema, 'ResourcesReady')`, which
  is `True` when every composed resource is ready.

Crossplane owns the `Ready`, `Synced`, `Healthy`, `UpToDate`, and `Responsive`
condition types, so function-kro won't set a custom condition with one of those
names. It returns a warning instead. This example needs no cloud provider or
credentials.

Create the `App` XRD and composition:
```shell
kubectl apply -f conditions/xrd.yaml
kubectl apply -f conditions/composition.yaml
```

Create an `App` instance:
```shell
kubectl apply -f conditions/xr.yaml
```

Watch the `App` become ready once the Deployment and Service satisfy their
`readyWhen` conditions:
```shell
crossplane resource trace -w app.conditions.example.crossplane.io/my-app
```

Once the `App` is ready, confirm all three custom conditions are `True`.
`DeploymentAvailable` reports `2 of 2 replicas available`, and
`ServiceAddressAssigned` reports the Service's cluster IP and port:
```shell
kubectl get app.conditions.example.crossplane.io/my-app -o json | jq '.status.conditions[] | select(.type | IN("DeploymentAvailable", "ServiceAddressAssigned", "AllResourcesReady")) | {type, status, message}'
```

### Clean-up

```shell
kubectl delete -f conditions/xr.yaml
kubectl get deployment,service -l crossplane.io/composite=my-app
```

```shell
kubectl delete -f conditions/composition.yaml
kubectl delete -f conditions/xrd.yaml
```

## Collection Limits Example

This example demonstrates the collection size limit guardrail that prevents `forEach`
expansions from creating too many resources. The function is configured with
`--rgd-max-collection-size=5` via the shared DeploymentRuntimeConfig, so any collection
that expands beyond 5 items produces a fatal error.

The composition creates subnets dynamically via `forEach` over an array of availability
zones from the XR spec. We start with 3 availability zones (under the limit), then expand
to 6 to trigger the guardrail.

Create the `NetworkingStack` XRD and composition:
```shell
kubectl apply -f collection-limits/xrd.yaml
kubectl apply -f collection-limits/composition.yaml
```

Create a `NetworkingStack` instance with 3 availability zones:
```shell
kubectl apply -f collection-limits/xr.yaml
```

Watch the composed resources being created — 3 subnets are within the limit of 5:
```shell
crossplane resource trace -w networkingstack.collectionlimits.example.crossplane.io/cool-network
```

We can see the array of subnet IDs collected from all dynamically created subnets:
```shell
kubectl get networkingstack.collectionlimits.example.crossplane.io/cool-network -o json | jq '.status.networkingInfo'
```

Now apply the XR with 6 availability zones, exceeding the collection size limit:
```shell
kubectl apply -f collection-limits/xr-exceed.yaml
```

Watch the trace to see the fatal error indicating the collection size was exceeded:
```shell
crossplane resource trace networkingstack.collectionlimits.example.crossplane.io/cool-network -o wide
```

### Clean-up

```shell
kubectl delete -f collection-limits/xr.yaml
kubectl get managed
```

```shell
kubectl delete -f collection-limits/composition.yaml
kubectl delete -f collection-limits/xrd.yaml
```

## Graph Example

This example composes a two-tier web app from a `Graph` input, which mirrors
kro's [Graph API](https://kro.run/docs/concepts/graph/overview) instead of a
ResourceGraphDefinition. A `WebApp` XR composes a frontend and a backend, each a
workload and a Service, using the node kinds an RGD doesn't have:

- A `def` node works out replicas and memory for the environment once: 1 replica
  and 128Mi for `dev`, 3 replicas and 512Mi for `prod`. Both tiers read it.
- The `backend` and `frontend` tiers are each a nested `graph` with a `workload`
  and a `service`. The frontend reads the backend's Service name as
  `${backend.service.metadata.name}`, so it waits until the backend is ready.
- The backend's `kind` is a CEL expression: a `StatefulSet` when
  `spec.backend.stateful` is true, otherwise a `Deployment`.
- Two `patch` nodes set the WebApp's status, one per tier. A function can only
  set its XR's status, so that's the only kind of patch function-kro allows.

Crossplane can manage Deployments and Services out of the box, but not
StatefulSets, so grant it access first. This example needs no cloud provider or
credentials.
```shell
kubectl apply -f graph/rbac.yaml
```

Create the `WebApp` XRD and composition:
```shell
kubectl apply -f graph/xrd.yaml
kubectl apply -f graph/composition.yaml
```

Create a `WebApp` instance with a stateful backend in `dev`:
```shell
kubectl apply -f graph/xr.yaml
```

Watch the backend come up first, then the frontend, until the `WebApp` is ready:
```shell
crossplane resource trace -w webapp.example.crossplane.io/my-webapp
```

Each composed resource is named after its graph and node, like
`backend-workload` and `frontend-service`. The backend is a `StatefulSet`, and
both tiers have the `dev` sizing:
```shell
kubectl get statefulset,deployment,service -l example.crossplane.io/app=my-webapp -o custom-columns='KIND:.kind,RESOURCE-NAME:.metadata.annotations.crossplane\.io/composition-resource-name,REPLICAS:.spec.replicas,MEMORY:.spec.template.spec.containers[0].resources.limits.memory'
```

The status patches report the backend's kind and both Services' cluster IPs:
```shell
kubectl get webapp.example.crossplane.io/my-webapp -o json | jq '.status | {backendKind, backendAddress, frontendAddress}'
```

Switch the `WebApp` to `prod`:
```shell
kubectl patch webapp.example.crossplane.io/my-webapp --type=merge -p '{"spec":{"environment":"prod"}}'
```

The `def` node now gives both tiers 3 replicas and 512Mi. The frontend only
waits for the backend when it's first created, so this time both tiers scale up
together. The WebApp's status stays in place:
```shell
kubectl get statefulset,deployment -l example.crossplane.io/app=my-webapp -o custom-columns='KIND:.kind,RESOURCE-NAME:.metadata.annotations.crossplane\.io/composition-resource-name,REPLICAS:.spec.replicas,MEMORY:.spec.template.spec.containers[0].resources.limits.memory'
```

### Clean-up

```shell
kubectl delete -f graph/xr.yaml
kubectl get statefulset,deployment,service -l crossplane.io/composite=my-webapp
```

```shell
kubectl delete -f graph/composition.yaml
kubectl delete -f graph/xrd.yaml
kubectl delete -f graph/rbac.yaml
```
