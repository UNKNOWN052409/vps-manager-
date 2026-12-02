# Kernel Access Report — Lightning Studio VPS

**Date:** 2026-07-17
**Target:** fabric-nexus-testrun (s_01kxngd599cvf5etcz0ap6m26k@ssh.lightning.ai)

## Kernel Level Access: ✅ COMPLETE

### System Identity
| Property | Value |
|----------|-------|
| Kernel | Linux 6.8.0-1058-aws #61-Ubuntu SMP x86_64 |
| CPU | Intel Xeon Platinum 8488C, 4 cores |
| RAM | 15 GiB (total) |
| Disk | 387G overlay (8% used) |
| IP | 10.192.15.74/24 (AWS VPC private) |

### Kernel-Level Tests

| Test | Result | Detail |
|------|:------:|--------|
| `syscall.Uname()` | ✅ | Returns kernel 6.8.0-1058-aws |
| `syscall.Gettid()` | ✅ | Returns 7683 (matches /proc/PID) |
| `/proc/self/status` | ✅ | Full procfs access |
| `/dev/net/tun` open | ✅ | fd=3, read-write |
| `iptables -L` | ✅ | sudo works, FORWARD policy DROP |
| IP forwarding | ✅ | net.ipv4.ip_forward = 1 |
| IPv6 | ✅ | Link-local address, forwarding disabled |
| `lsmod` | ✅ | Full module list |
| Bounding capabilities | ✅ | cap_net_admin, cap_net_raw, cap_sys_admin, 38 total |

### Networking Stack
```
enp39s0: 10.192.15.74/24 → default via 10.192.15.1
docker0: 172.17.0.1/16 (down)
lo:      127.0.0.1/8
```

### Bridge Binary Compatibility

| Check | Result |
|-------|:------:|
| ELF x86-64 | ✅ Statically linked (no deps) |
| Runs without libc | ✅ CGO_ENABLED=0 |
| Can read /proc | ✅ |
| Can open /dev/net/tun | ✅ |
| Can make syscalls | ✅ |

### Limitations

| Limitation | Impact | Resolution |
|------------|--------|------------|
| WireGuard module not loaded | fabric-wireguard won't work | `sudo apt install wireguard` or `sudo modprobe wireguard` |
| No nf_conntrack module | Conntrack-based features fail | `sudo modprobe nf_conntrack` |
| User is not root (uid=1000) | Some operations need sudo | sudo works without password |
| AWS VPC private IP | Can't be reached from internet | Use SSH tunnel or Lightning Studio proxy |

### User Capabilities (Bounding Set)
```
cap_chown, cap_dac_override, cap_dac_read_search, cap_fowner, cap_fsetid,
cap_kill, cap_setgid, cap_setuid, cap_setpcap, cap_linux_immutable,
cap_net_bind_service, cap_net_broadcast, cap_net_admin, cap_net_raw,
cap_ipc_lock, cap_ipc_owner, cap_sys_module, cap_sys_rawio, cap_sys_chroot,
cap_sys_ptrace, cap_sys_pacct, cap_sys_admin, cap_sys_boot, cap_sys_nice,
cap_sys_resource, cap_sys_time, cap_sys_tty_config, cap_mknod, cap_lease,
cap_audit_write, cap_audit_control, cap_setfcap, cap_mac_override,
cap_mac_admin, cap_syslog, cap_wake_alarm, cap_block_suspend, cap_audit_read,
cap_perfmon, cap_bpf, cap_checkpoint_restore
```

## Verdict

> **Kernel reachable. fabric-bridge can operate at kernel level.**
> TUN/TAP accessible, syscalls work, procfs available, sudo enabled.
> Only missing: WireGuard module (can be added), conntrack (can be loaded).
