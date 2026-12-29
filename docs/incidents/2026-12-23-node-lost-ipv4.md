# k3s node lost its IPv4 address (December 23–29, 2026)

The k3s node lost `192.168.1.163`, so nothing on the network could reach the cluster for about six days. The VM and k3s kept running the whole time. Times are local time.

## What happened

| When | What |
|---|---|
| Dec 23, 3:00 AM | The nightly Minecraft restart ran. |
| Dec 23, 3:03 AM | The node stalled for about two minutes. Longhorn's iSCSI connections timed out and the Kubernetes API was slow. |
| Dec 23, 3:04 AM | `systemd-networkd` logged `ens18: Could not set DHCPv6 address: Connection timed out`, then `ens18: Failed`. |
| Dec 23, 6:00 PM | First `network is unreachable` error: the IPv4 address was gone. |
| Dec 29, about 6:24 PM | `sudo networkctl reconfigure ens18` brought the address back. |

## Cause

The node got its address by DHCP. When networkd marks a link as failed, it stops renewing the DHCP lease. The address kept working until it was removed that evening, most likely when the lease ran out.

Everything on the node that talks to `192.168.1.163:6443` or the internet then failed: Cilium, cloudflared, cert-manager, monitoring, playit and the Minecraft broadcaster.

**Not proven:** what caused the 3:03 AM stall. It came just after the nightly Minecraft restart, so extra load is a likely suspect.

## Also found: udev was down

`systemd-udevd` had crashed and given up restarting. The log shows `Failed to create inotify descriptor: Too many open files`, the same inotify limit that stopped Cilium on December 23. The `node-tuning` DaemonSet has since raised the limit from 128 to 1024. udev has to be started again by hand, and netplan can't apply changes without it.

## Static IP

A static address has no lease to renew, so a failed link no longer costs the node its IPv4 address.

**Status:** the config is saved on the node but not applied yet. The first try stopped because udev was down, and the node is still using DHCP. A reboot would also apply it.

`/etc/netplan/60-static-ip.yaml` overrides `dhcp4: true` in `50-cloud-init.yaml`. It was created with:

```bash
sudo netplan set --origin-hint=60-static-ip 'ethernets.ens18={dhcp4: false, addresses: [192.168.1.163/24], routes: [{to: default, via: 192.168.1.254}], nameservers: {addresses: [192.168.1.254]}}'
```

To apply it, start udev first. `netplan try` undoes the change after 2 minutes unless you press Enter:

```bash
sudo systemctl reset-failed
sudo systemctl start systemd-udevd-control.socket systemd-udevd-kernel.socket systemd-udevd.service
sudo netplan try
ip -4 addr show ens18    # static when it no longer says "dynamic"
```

Also reserve `192.168.1.163` for the VM's MAC address on the router, so the router never gives that address to another device. The MAC is in Proxmox under the VM's Hardware tab.

## If it happens again

Signs: the VM is running in Proxmox, but `192.168.1.163` doesn't answer ping, SSH or `kubectl`.

In the VM's Proxmox console:

```bash
ip -br -4 a                          # is 192.168.1.163 on ens18?
networkctl status ens18              # "failed" means networkd gave up on the link
journalctl -u systemd-networkd -g ens18 -n 30 --no-pager
sudo networkctl reconfigure ens18    # brings it back without a reboot
```

Pods recover by themselves, but some wait up to 5 minutes between retries. Two were worth restarting by hand:

```bash
# playit retried so often that its API rate-limited it (TooManyRequests)
kubectl -n minecraft-bedrock rollout restart deploy/minecraft-playit
# the broadcaster was stuck in ImagePullBackOff
kubectl -n minecraft-bedrock rollout restart deploy/minecraft-broadcaster
```

## Loading the laptop's Minecraft world

During the outage people played on a copy of the world on a laptop. That world was loaded into the cluster on December 29, using the restore process in `services/minecraft-bedrock/README.md` ("Restoring").

1. Converted the laptop's `survival-2026-12-29_1319.zip` to `survival.20261229-131900.mcworld`. A `.mcworld` has the world files at the top level, not in a `survival/` folder.
2. Copied it to the backups volume and compared checksums:

   ```bash
   F=survival.20261229-131900.mcworld
   kubectl -n minecraft-bedrock exec -i deploy/minecraft-bedrock -c bedrockifier -- sh -c "cat > /data/$F" < $F
   ```

3. Ran the `minecraft-restore-request` job with that file as `SOURCE`, then restarted the server.

The server started on the new world with Farmer's Delight, Modern Furniture and the pause pack loaded.

**This replaced the cluster's world.** Anything done on the cluster after 2:10 PM on December 23, when the laptop's copy was made, isn't in the new world. The old world is kept in:

- `worlds/.before-restore` on the data volume, until the next restore
- `prestart/prestart-20261229-232808.tar.gz` on the backups volume, which is one of the 7 newest snapshots kept, so about a week

To go back, restore that snapshot the same way.
