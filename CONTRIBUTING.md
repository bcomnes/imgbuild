# Contributing

## Guidelines

- Patches, ideas, and changes are welcome.
- Bug fixes are almost always welcome.
- New features are sometimes welcome:
  - Please open an issue to discuss the idea **before** investing significant time.
  - The proposal may be rejected.
  - If you’d rather skip the discussion and jump straight into implementation, be prepared to maintain a fork if the idea is respectfully declined.
- Please follow the style of the existing code.
- All tests must pass.
- New features or code paths must include tests.
- Aim for 100% test coverage.
- Questions are welcome! However, unless there is an official support contract in place, support is not guaranteed.
- Contributors reserve the right to walk away from the project at any time, with or without notice.

## Publishing releases

Both `make publish` and the [release workflow](.github/workflows/release.yml) use the `goversion` tool pinned in `go.mod`.
The pre-publish hook builds the archives and checksums into `dist/`; `goversion` uploads them to a GitHub Release draft and publishes it only after every upload succeeds.
This is the default flow, including when GitHub release immutability is enabled.
If an upload fails and leaves a draft, retry `make publish` from the same release commit without bumping the version again.

## Publishing the JSON Schema

The [release workflow](.github/workflows/release.yml) uses `goversion publish -major-branch` to advance the moving `vN` ref when it publishes a release, including prereleases.
For the `0.x` release line that ref is `v0`, so schema URLs using it will resolve after the first release that includes the schema.
The filename `imgbuild-v1.schema.json` versions the configuration format independently of the tool's release line.
