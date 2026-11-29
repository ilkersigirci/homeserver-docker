# Computer power

The Devices dashboard turns computers on and off with Wake on LAN switches,
defined in [`configuration.yaml`](../../configs/home-assistant/configuration.yaml).
Turning a switch on sends a magic packet. Turning it off runs a shell command
that shuts the computer down over SSH. The switch reads its state by pinging the
computer every 30 seconds, so it changes after the computer finishes booting or
shutting down.

## SSH files

Home Assistant reads its SSH files from `secrets/home-assistant/ssh/`, mounted
read-only at `/ssh`. The directory is not in Git and must exist before the
container starts.

| File | Contents |
| --- | --- |
| `id_ed25519`, `id_ed25519.pub` | Key used only by Home Assistant. Create it with `ssh-keygen -t ed25519 -N "" -C home-assistant@rpi0 -f id_ed25519`. |
| `known_hosts` | Pinned host key of each target. Compare `ssh-keyscan -t ed25519 <ip>` with `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the target. |
| `config` | A single `Host *` block, because Home Assistant connects by IP. It sets `User root`, `IdentityFile`, `IdentitiesOnly yes`, `UserKnownHostsFile`, `StrictHostKeyChecking yes`, `BatchMode yes` and `RequestTTY no`, with the key and host key paths under `/ssh`. |

On each target, add the public key to root's `authorized_keys`. On Proxmox, this
file is `/etc/pve/priv/authorized_keys`. The options let the key run only
`poweroff`, and only from rpi0's LAN address, `192.168.2.12`:

```text
restrict,from="192.168.2.12",command="/usr/bin/systemctl poweroff" ssh-ed25519 AAAA... home-assistant@rpi0
```

Any authenticated session runs `poweroff`. To test the key without shutting
the target down, authenticate without opening a session:

```bash
docker exec home-assistant sh -c 'timeout 8 ssh -v -N -F /ssh/config "$NAS_MACHINE_IP"' 2>&1 | grep -E "Authenticated|key options"
```

If you replace the key, update every target's `authorized_keys`.

## Add a computer

1. Add custom fields such as `NAS_MACHINE_IP` and `NAS_MACHINE_MAC` with its address and
    MAC address to the `Homeserver.devices` vault item. Map the fields in
    [`ansible/host_vars/rpi0.yml`](../../ansible/host_vars/rpi0.yml) and pass them in
    [`apps/home-assistant.yml`](../../apps/home-assistant.yml).
2. Add its host key to `known_hosts`, and its `authorized_keys` entry on the
    computer.
3. In `configuration.yaml`, add a `shell_command` that runs
    `ssh -F /ssh/config "$<IP field>"`. Add a `wake_on_lan` switch with
    `mac` and `host` from `!env_var` and `turn_off` calling that command.
4. Add a tile for the switch on the
    [Devices dashboard](../../configs/home-assistant/dashboards/smart-devices.yaml).
    The icon toggles the switch, and the name opens its dialog.
