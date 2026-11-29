# Computer power

The computer switches in
[`configuration.yaml`](../../configs/home-assistant/configuration.yaml) read
their state from a ping every 30 seconds, so a switch changes only after the
computer finishes booting or shutting down.

## SSH files

`secrets/home-assistant/ssh/` is not in Git and must exist before the container
starts.

- `id_ed25519` and `id_ed25519.pub`: the key only HA uses. Create it with
  `ssh-keygen -t ed25519 -N "" -C home-assistant@rpi0 -f id_ed25519`.
- `known_hosts`: each target's pinned host key. Compare
  `ssh-keyscan -t ed25519 <ip>` with
  `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the target.
- `config`: a single `Host *` block with `User root`,
  `IdentityFile /ssh/id_ed25519`, `IdentitiesOnly yes`,
  `UserKnownHostsFile /ssh/known_hosts`, `StrictHostKeyChecking yes`,
  `BatchMode yes`, `ConnectTimeout 5` and `RequestTTY no`.

## Targets

On each target, add this line to root's `authorized_keys`, with the public key
in place of `ssh-ed25519 AAAA...`. On Proxmox, the file is
`/etc/pve/priv/authorized_keys`. The line lets the key run only `poweroff`, and
only from rpi0's LAN address:

```text
restrict,from="192.168.2.12",command="/usr/bin/systemctl poweroff" ssh-ed25519 AAAA... home-assistant@rpi0
```

Any authenticated session powers the target off. To test the key without that,
authenticate without opening a session:

```bash
docker exec home-assistant sh -c 'timeout 8 ssh -v -N -F /ssh/config "$NAS_MACHINE_IP"' 2>&1 | grep -E "Authenticated|key options"
```

After replacing the key, update every target's `authorized_keys`.

## Add a computer

Copy the NAS entries in `ansible/host_vars/rpi0.yml`, `apps/home-assistant.yml`,
`configuration.yaml` and the Devices dashboard, and add the new IP and MAC
fields to the vault item. Then pin the computer's host key and add the
`authorized_keys` line on it.
