# microute-importer

microute-importer is a headless service for MikroTik RouterOS 7 that keeps firewall address-lists in sync with remote IP lists.

It runs as a RouterOS container, reads a YAML config from local storage on every cycle, downloads the configured lists, validates and aggregates the prefixes, and applies only the difference to `/ip firewall address-list` and `/ipv6 firewall address-list` through the RouterOS API.

- Entries are managed incrementally: unchanged entries are never removed, so there is no window with an empty list.
- If a source is unavailable or returns an empty list, its existing entries are kept.
- IPv4 and IPv6 prefixes are routed to the matching address-list menu automatically.
- Duplicates and nested prefixes are removed, adjacent prefixes are merged.
- Only entries with the comment `microute:<source name>` are touched; manually added entries are left as is.
- The config and the interval are re-read every cycle, no restart is needed after editing.

## Installation

Requirements: RouterOS 7 on ARM64 or x86 with the `container` package installed and external storage (USB disk). The commands below assume the disk is `usb1`; check yours with `/disk print`.

Enable container mode (requires confirmation by pressing the reset button or a power cycle):

```routeros
/system/device-mode/update container=yes
```

Create a network for the container:

```routeros
/interface/veth/add name=veth-microute address=172.17.0.2/24 gateway=172.17.0.1
/interface/bridge/add name=containers
/interface/bridge/port/add bridge=containers interface=veth-microute
/ip/address/add address=172.17.0.1/24 interface=containers
/ip/firewall/nat/add chain=srcnat action=masquerade src-address=172.17.0.0/24
```

Create an API user restricted to the container address:

```routeros
/user/group/add name=microute policy=api,read,write
/user/add name=microute group=microute address=172.17.0.2/32 password=CHANGE_ME
/ip/service/set api disabled=no address=172.17.0.0/24
```

If the `input` chain drops traffic by default, allow TCP port 8728 from `172.17.0.2`.

The container commands use RouterOS 7.25 syntax; older 7.x releases use `name=` in envs and mounts and `envlist=`, `mounts=` in `/container/add`.

Put the config to `usb1/microute/config.yaml` (see [config.example.yaml](config.example.yaml)), then create and start the container:

```routeros
/container/config/set registry-url=https://ghcr.io tmpdir=usb1/tmp

/container/envs/add list=microute key=ROUTEROS_ADDRESS value=172.17.0.1:8728
/container/envs/add list=microute key=ROUTEROS_USER value=microute
/container/envs/add list=microute key=ROUTEROS_PASSWORD value=CHANGE_ME

/container/mounts/add list=microute-config src=usb1/microute dst=/config

/container/add remote-image=poma4ka/microute-importer:latest interface=veth-microute \
    root-dir=usb1/containers/microute envlists=microute mountlists=microute-config \
    logging=yes start-on-boot=yes
/container/start [find where interface=veth-microute]
```

Images are published to `ghcr.io/poma4ka/microute-importer` on every `v*` tag (`X.Y.Z`, `X.Y`, `latest`). If the package is private, set `username` and `password` (a token with `read:packages`) in `/container/config`.

Service output is written to the RouterOS log (`/log print where topics~"container"`).

### Environment

| Variable            | Required | Default               | Description                           |
|---------------------|----------|-----------------------|---------------------------------------|
| `ROUTEROS_ADDRESS`  | yes      |                       | RouterOS API address, `host:port`     |
| `ROUTEROS_USER`     | yes      |                       | API user                              |
| `ROUTEROS_PASSWORD` | no       |                       | API password                          |
| `CONFIG_PATH`       | no       | `/config/config.yaml` | Path to the config inside the container |

## Usage

```yaml
interval: 6h

sources:
  - name: aws
    list: fin-dc
    url: https://cloud-ip-ranges.com/download/aws.txt

  - name: manual
    list: fin-dc
    addresses:
      - 203.0.113.0/24
      - 2001:db8::/32
```

| Field                 | Description |
|-----------------------|-------------|
| `interval`            | Delay before the next cycle, Go duration format (`30m`, `6h`). Minimum `1m`. |
| `sources[].name`      | Unique source name (`A-Z a-z 0-9 _ . -`). Used in the entry comment. |
| `sources[].list`      | Target address-list name. |
| `sources[].url`       | Plain-text list, one IP or CIDR per line. Text after the first token, `#` and `;` comments are ignored. |
| `sources[].addresses` | Static IPs or CIDRs. Can be combined with `url`. |

Every source needs `url`, `addresses` or both. Removing a source from the config removes its entries on the next cycle. If the config becomes invalid, the service logs the error and keeps using the last valid one.

When the same prefix belongs to several sources in one list, it is assigned to the first source in the config.

If a source or the router API is unavailable, the next cycle starts after 1 minute, and the delay doubles on each failure up to `interval`.
