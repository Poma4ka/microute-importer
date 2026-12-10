# microute-importer

microute-importer is a headless service for MikroTik RouterOS 7 that keeps firewall address-lists in sync with remote IP lists.

It runs as a RouterOS container, reads a YAML config from local storage on every cycle, downloads the configured lists, validates and aggregates the prefixes, and applies only the difference to `/ip firewall address-list` and `/ipv6 firewall address-list` through the RouterOS API.

- Entries are managed incrementally: unchanged entries are never removed, so there is no window with an empty list.
- If a list cannot be downloaded or has no usable prefixes, its existing entries are kept and a warning is logged.
- IPv4 and IPv6 prefixes are routed to the matching address-list menu automatically.
- Duplicates and nested prefixes are removed, adjacent prefixes are merged.
- Entry properties (`list`, `comment`, `timeout`, ...) are set per list; only entries created by the service are touched.
- The config and the interval are re-read every cycle, no restart is needed after editing.

## Installation

Requirements: RouterOS 7 on x86, ARM64 or ARM (v7) with the `container` package installed and external storage (USB disk). The commands below assume the disk is `usb1`; check yours with `/disk print`.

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

Images for `linux/amd64`, `linux/arm64` and `linux/arm/v7` are published to `ghcr.io/poma4ka/microute-importer` on every `v*` tag (`X.Y.Z`, `X.Y`, `latest`). If the package is private, set `username` and `password` (a token with `read:packages`) in `/container/config`.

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
family: all

lists:
  - name: aws
    url: https://cloud-ip-ranges.com/download/aws.txt
    list: fin-dc
    comment: AWS ranges

  - name: manual
    addresses:
      - 203.0.113.0/24
      - 2001:db8::/32
    list: fin-dc
    timeout: 1d
```

| Field               | Description |
|---------------------|-------------|
| `interval`          | Delay before the next cycle, Go duration format (`30m`, `6h`). Minimum `1m`. |
| `family`            | `all` (default), `ipv4` or `ipv6`. Prefixes of other families are skipped and their entries removed. |
| `lists[].name`      | Unique name (`A-Z a-z 0-9 _ . -`). Identifies the entries owned by the list. |
| `lists[].url`       | Plain-text list, one IP or CIDR per line. |
| `lists[].addresses` | Static IPs or CIDRs. Can be combined with `url`. |
| `lists[].<property>` | Any other key is an address-list entry property passed to RouterOS as is: `list` (required), `comment`, `timeout`, `disabled`, ... `address` is set by the service. |

Every list needs `url`, `addresses` or both.

Lists are parsed line by line: the first token of a line (separated by whitespace or `,`) is taken as an IP or CIDR, text after `#` or `;` is a comment, and lines that do not parse are skipped. CRLF line endings and a UTF-8 BOM are supported. A downloaded list without usable prefixes is treated as failed.

### Entry properties

Property values are validated by RouterOS; rejected entries are reported in the log.

Entries are marked with the comment `microute:<name>`; the `comment` property is appended to it, e.g. `microute:aws AWS ranges`. Only marked entries are managed, manually added entries are left as is.

When properties change, existing entries are updated in place. Entries with `timeout` have their timeout renewed on every cycle, so `timeout` should be longer than `interval`. Removing `timeout` turns the entries back into static ones.

### Behavior

- Overlapping prefixes are allowed. Within one list nested prefixes are dropped; across lists only identical prefixes in the same address-list are deduplicated, and such a prefix is assigned to the first list in the config.
- Removing a list from the config removes its entries on the next cycle.
- If the config becomes invalid, the service logs the error and keeps using the last valid one.
- If a list or the router API is unavailable, the next cycle starts after 1 minute, and the delay doubles on each failure up to `interval`.

### Logs

Every cycle logs the status of each list, then lists removed from the config, then a summary:

```
level=INFO msg="list synced" name=aws list=fin-dc prefixes=3 added=2 updated=0 removed=1 unchanged=0
level=INFO msg="list synced" name=other list=fin-dc prefixes=3 added=2 updated=0 removed=0 unchanged=0 duplicates=1
level=WARN msg="list skipped, existing entries kept" name=broken list=proxy-b kept=3 err="unexpected status 500"
level=INFO msg="list removed from config, entries deleted" name=old removed=2
level=WARN msg="sync finished" lists=3 failed=1 added=4 updated=0 removed=3 unchanged=3 duplicates=1 rejected=0 duration=130ms
```
