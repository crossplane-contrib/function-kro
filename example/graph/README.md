# Graph Example

Composes a two-tier web app from a `Graph` input, which mirrors kro's
[Graph API](https://kro.run/docs/concepts/graph/overview). It uses the node
kinds an RGD doesn't have, with no cloud provider needed. See the
[Graph Example](../README.md#graph-example) in the top-level README for the
full walkthrough on a live cluster.

- A `def` node works out replicas and memory for the environment once, and both
  tiers read it.
- The `backend` and `frontend` tiers are each a nested `graph` with a
  `workload` and a `service`. Other nodes read them as `backend.service`,
  `frontend.workload` and so on.
- The backend's `kind` is a CEL expression: a `StatefulSet` when
  `spec.backend.stateful` is true, otherwise a `Deployment`.
- Two `patch` nodes set the WebApp's status, one per tier.

## Render it locally

Start function-kro from the repository root:

```shell
go run . --insecure --debug
```

Render the example:

```shell
cd example/graph
crossplane render -r -x xr.yaml composition.yaml functions.yaml --required-schemas=schemas/
```

Only the backend renders: a `StatefulSet` and a `Service`, named
`backend-workload` and `backend-service`. The frontend reads the backend
Service's name, so it waits until the backend is ready. The status already has
`backendKind: StatefulSet`, while `backendAddress` stays empty because the
Service has no cluster IP yet.

Add `--observed-resources=observed.yaml`, which reports both tiers running:

```shell
crossplane render -r -x xr.yaml composition.yaml functions.yaml --required-schemas=schemas/ --observed-resources=observed.yaml
```

Now the frontend renders too, with `BACKEND_URL` pointing at the backend
Service, and the status has both tiers' addresses.
