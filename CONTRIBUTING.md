# Contributing to DogGO

Thanks for helping out! Bug reports, ideas and questions go in
[GitHub issues](https://github.com/vietnguyen2358/DogGO/issues).

## Licensing of contributions

DogGO's code is released under the [MIT License](LICENSE). By submitting a
pull request, you agree to license your contribution under the MIT License.

The mascot artwork in `frontend/public/` (the DogGO gopher, the bell
animation and the favicon) is adapted from the Go gopher by Renée French and
licensed separately under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/);
see the Credits section of the [README](README.md#credits).

## Before opening a pull request

Run the checks listed under "Verification Steps" in [CLAUDE.md](CLAUDE.md):
backend tests, lint and the Postgres-backed tests, plus `pnpm run lint` and
`pnpm test` in `frontend/`.
