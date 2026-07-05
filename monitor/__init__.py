"""
System Health Monitor - Core package for system health monitoring.

Provides:
- Metrics collection (CPU, memory, disk, network, load, processes)
- Health status evaluation (healthy, warning, critical)
- Configurable thresholds and check intervals
- Structured JSON logging
- Metrics history with rolling window
- Plugin system for custom checks
- Prometheus metrics endpoint
- Graceful shutdown handling
"""

from .core import HealthMonitor
from .config import MonitorConfig, ThresholdConfig, load_config
from .health import HealthStatus, HealthCheckResult
from .collectors import (
    CPUCollector,
    MemoryCollector,
    DiskCollector,
    NetworkCollector,
    LoadCollector,
    ProcessCollector,
    BaseCollector,
)

__version__ = "1.0.0"

__all__ = [
    "HealthMonitor",
    "MonitorConfig",
    "ThresholdConfig",
    "load_config",
    "HealthStatus",
    "HealthCheckResult",
    "CPUCollector",
    "MemoryCollector",
    "DiskCollector",
    "NetworkCollector",
    "LoadCollector",
    "ProcessCollector",
    "BaseCollector",
]