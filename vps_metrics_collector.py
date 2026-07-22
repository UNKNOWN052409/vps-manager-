#!/usr/bin/env python3
"""Collect REAL system metrics from this Lightning AI VPS."""
import json, time, os, sys
import psutil

def collect():
    m = {}
    m["cpu"] = psutil.cpu_percent(interval=0.1)
    m["cpu_count"] = psutil.cpu_count()
    mem = psutil.virtual_memory()
    m["mem"] = mem.percent
    m["mem_used_gb"] = round(mem.used / (1024**3), 2)
    load = psutil.getloadavg() if hasattr(psutil, "getloadavg") else (0, 0, 0)
    m["load_1"] = round(load[0], 2)
    m["load_5"] = round(load[1], 2)
    m["procs"] = len(list(psutil.process_iter()))
    try:
        m["conns"] = len(psutil.net_connections())
    except (psutil.AccessDenied, Exception):
        m["conns"] = -1
    disk = psutil.disk_usage("/")
    m["disk"] = disk.percent
    net = psutil.net_io_counters()
    m["net_sent_mb"] = round(net.bytes_sent / (1024**2), 2)
    m["net_recv_mb"] = round(net.bytes_recv / (1024**2), 2)
    io = psutil.disk_io_counters()
    if io:
        m["disk_read_mb"] = round(io.read_bytes / (1024**2), 2)
        m["disk_write_mb"] = round(io.write_bytes / (1024**2), 2)
    m["t"] = time.time()
    m["host"] = os.uname().nodename
    return m

duration = int(sys.argv[1]) if len(sys.argv) > 1 else 30
interval = int(sys.argv[2]) if len(sys.argv) > 2 else 5

all_m = []
start = time.time()
while time.time() - start < duration:
    try:
        m = collect()
        all_m.append(m)
        print("[%s] cpu=%.1f%% mem=%.1f%% load=%.2f procs=%d" % (
            time.strftime("%H:%M:%S"), m["cpu"], m["mem"], m["load_1"], m["procs"]))
    except Exception as e:
        print("err: %s" % e)
    time.sleep(interval)

out = "/teamspace/studios/this_studio/real_vps_metrics.json"
with open(out, "w") as f:
    json.dump(all_m, f, indent=2)
print("Saved %d samples to %s" % (len(all_m), out))

cpus = [x["cpu"] for x in all_m if x.get("cpu", -1) >= 0]
mems = [x["mem"] for x in all_m if x.get("mem", -1) >= 0]
loads = [x["load_1"] for x in all_m]
if cpus:
    print("CPU:  min=%.1f%% max=%.1f%% avg=%.1f%%" % (min(cpus), max(cpus), sum(cpus)/len(cpus)))
    print("Mem:  min=%.1f%% max=%.1f%% avg=%.1f%%" % (min(mems), max(mems), sum(mems)/len(mems)))
    print("Load: min=%.2f max=%.2f avg=%.2f" % (min(loads), max(loads), sum(loads)/len(loads)))
    print("Total: %d samples over %ds" % (len(all_m), duration))
