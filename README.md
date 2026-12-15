# fleetctl

`fleetctl` is the command-line client for the fleetcom API, which runs a fleet of Kubernetes
clusters across AWS accounts. You log in with your OIDC identity, then manage accounts, clusters
and the jobs that change them.

## Install

Homebrew (macOS and Linux):

```sh
brew install loafoe/tap/fleetctl
```

Or download an archive for your platform from the
[releases](https://github.com/loafoe/fleetctl/releases) and check it against `SHA256SUMS`. On
macOS, a binary downloaded through a browser is quarantined and Gatekeeper refuses it (it is
not notarized); `xattr -d com.apple.quarantine fleetctl` clears that. Homebrew installs don't
need this.

From source (Go, the version in `go.mod`):

```sh
go install github.com/loafoe/fleetctl/cmd/fleetctl@latest
```

## Use

```sh
fleetctl login --server https://fleet.example.com    # OAuth device flow; opens your browser
fleetctl whoami                                      # identity, groups, role and permissions
fleetctl clusters list
fleetctl clusters get acme --spec > acme.yaml        # the spec alone, to edit
fleetctl clusters preview acme -f acme.yaml          # what applying it would change
fleetctl clusters apply acme -f acme.yaml            # store it and run the update
fleetctl jobs logs -f --stack acme                   # follow what a cluster's job is doing
fleetctl clusters kubeconfig acme                    # write the cluster's admin kubeconfig (0600)
```

`fleetctl --help` and `fleetctl <command> --help` cover the rest.

- **Server**: `--server`, else `$FLEETCTL_SERVER`, else the server you last logged in to.
- **Login** settings (issuer, client ID, scopes) come from the server's `/auth/config`;
  `fleetctl login --issuer … --client-id …` overrides them.
- **Tokens** are stored in `$FLEETCTL_CONFIG`, by default `fleetctl/config.json` in your user
  config directory (`~/Library/Application Support` on macOS, `~/.config` on Linux), mode 0600.
  Refresh tokens are renewed and saved automatically.
- **Automation**: set `FLEETCTL_TOKEN` to a bearer token. There is deliberately no `--token`
  flag, so tokens stay off command lines.
- **Output**: `-o table|yaml|json`; colour is off with `--no-color`, `NO_COLOR`, `TERM=dumb`, or
  when the output is not a terminal.
- **Shell completion**: `fleetctl completion bash|zsh|fish|powershell` (Homebrew installs it).

## Licence

Apache License 2.0, see [LICENSE](LICENSE).
