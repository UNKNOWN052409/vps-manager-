"""
Configuration management for the System Health Monitor.

Provides configurable thresholds, check intervals, and logging settings.
Supports loading from YAML/JSON files and environment variables.
"""

import os
import json
from dataclasses import dataclass, field, asdict
from typing import Optional, Dict, Any, List
from pathlib import Path


@dataclass
class ThresholdConfig:
    """Threshold configuration for a single metric."""
    warning: float
    critical: float
    unit: str = ""
    description: str = ""


@dataclass
class CollectorConfig:
    """Configuration for a specific collector."""
    enabled: bool = True
    interval: float = 10.0  # seconds
    thresholds: Dict[str, ThresholdConfig] = field(default_factory=dict)
    options: Dict[str, Any] = field(default_factory=dict)


@dataclass
class LoggingConfig:
    """Logging configuration."""
    level: str = "INFO"
    json_format: bool = True
    file_path: Optional[str] = None
    max_file_size: int = 10 * 1024 * 1024  # 10 MB
    backup_count: int = 5
    stdout: bool = True


@dataclass
class PrometheusConfig:
    """Prometheus metrics endpoint configuration."""
    enabled: bool = True
    host: str = "0.0.0.0"
    port: int = 9090
    path: str = "/metrics"


@dataclass
class HistoryConfig:
    """Metrics history configuration."""
    enabled: bool = True
    max_samples: int = 1000
    retention_seconds: int = 3600  # 1 hour


@dataclass
class PluginConfig:
    """Plugin system configuration."""
    enabled: bool = True
    plugin_dirs: List[str] = field(default_factory=list)
    custom_checks: Dict[str, Dict[str, Any]] = field(default_factory=dict)


@dataclass
class MonitorConfig:
    """Main configuration for the health monitor."""
    check_interval: float = 10.0  # seconds
    collectors: Dict[str, CollectorConfig] = field(default_factory=dict)
    logging: LoggingConfig = field(default_factory=LoggingConfig)
    prometheus: PrometheusConfig = field(default_factory=PrometheusConfig)
    history: HistoryConfig = field(default_factory=HistoryConfig)
    plugins: PluginConfig = field(default_factory=PluginConfig)

    # Default thresholds for built-in collectors
    cpu_thresholds: Dict[str, ThresholdConfig] = field(default_factory=lambda: {
        "percent": ThresholdConfig(warning=70.0, critical=90.0, unit="%", description="CPU usage percentage"),
        "load_1m": ThresholdConfig(warning=2.0, critical=4.0, unit="", description="1-minute load average"),
        "load_5m": ThresholdConfig(warning=1.5, critical=3.0, unit="", description="5-minute load average"),
        "load_15m": ThresholdConfig(warning=1.0, critical=2.0, unit="", description="15-minute load average"),
    })

    memory_thresholds: Dict[str, ThresholdConfig] = field(default_factory=lambda: {
        "percent": ThresholdConfig(warning=75.0, critical=90.0, unit="%", description="Memory usage percentage"),
        "available_mb": ThresholdConfig(warning=500.0, critical=100.0, unit="MB", description="Available memory in MB"),
    })

    disk_thresholds: Dict[str, ThresholdConfig] = field(default_factory=lambda: {
        "percent": ThresholdConfig(warning=80.0, critical=95.0, unit="%", description="Disk usage percentage"),
        "free_gb": ThresholdConfig(warning=5.0, critical=1.0, unit="GB", description="Free disk space in GB"),
    })

    network_thresholds: Dict[str, ThresholdConfig] = field(default_factory=lambda: {
        "bytes_sent_per_sec": ThresholdConfig(warning=100_000_000, critical=500_000_000, unit="B/s", description="Network send rate"),
        "bytes_recv_per_sec": ThresholdConfig(warning=100_000_000, critical=500_000_000, unit="B/s", description="Network receive rate"),
    })

    process_thresholds: Dict[str, ThresholdConfig] = field(default_factory=lambda: {
        "count": ThresholdConfig(warning=300, critical=500, unit="", description="Total process count"),
        "zombie_count": ThresholdConfig(warning=5, critical=20, unit="", description="Zombie process count"),
    })

    def to_dict(self) -> Dict[str, Any]:
        """Convert config to dictionary."""
        return asdict(self)

    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> "MonitorConfig":
        """Create config from dictionary."""
        # Handle nested dataclasses
        collectors = {}
        for name, cfg in data.get("collectors", {}).items():
            thresholds = {}
            for t_name, t_cfg in cfg.get("thresholds", {}).items():
                thresholds[t_name] = ThresholdConfig(**t_cfg)
            collectors[name] = CollectorConfig(
                enabled=cfg.get("enabled", True),
                interval=cfg.get("interval", 10.0),
                thresholds=thresholds,
                options=cfg.get("options", {}),
            )

        logging_cfg = data.get("logging", {})
        logging = LoggingConfig(**logging_cfg)

        prometheus_cfg = data.get("prometheus", {})
        prometheus = PrometheusConfig(**prometheus_cfg)

        history_cfg = data.get("history", {})
        history = HistoryConfig(**history_cfg)

        plugins_cfg = data.get("plugins", {})
        plugins = PluginConfig(**plugins_cfg)

        # Handle thresholds
        cpu_thresholds = {}
        for name, cfg in data.get("cpu_thresholds", {}).items():
            cpu_thresholds[name] = ThresholdConfig(**cfg)

        memory_thresholds = {}
        for name, cfg in data.get("memory_thresholds", {}).items():
            memory_thresholds[name] = ThresholdConfig(**cfg)

        disk_thresholds = {}
        for name, cfg in data.get("disk_thresholds", {}).items():
            disk_thresholds[name] = ThresholdConfig(**cfg)

        network_thresholds = {}
        for name, cfg in data.get("network_thresholds", {}).items():
            network_thresholds[name] = ThresholdConfig(**cfg)

        process_thresholds = {}
        for name, cfg in data.get("process_thresholds", {}).items():
            process_thresholds[name] = ThresholdConfig(**cfg)

        return cls(
            check_interval=data.get("check_interval", 10.0),
            collectors=collectors,
            logging=logging,
            prometheus=prometheus,
            history=history,
            plugins=plugins,
            cpu_thresholds=cpu_thresholds,
            memory_thresholds=memory_thresholds,
            disk_thresholds=disk_thresholds,
            network_thresholds=network_thresholds,
            process_thresholds=process_thresholds,
        )


def load_config(config_path: Optional[str] = None) -> MonitorConfig:
    """
    Load configuration from file or environment.

    Priority:
    1. Explicit config_path argument
    2. MONITOR_CONFIG environment variable
    3. ./monitor.yaml or ./monitor.json
    4. ~/.config/monitor/config.yaml
    5. Default configuration

    Args:
        config_path: Optional path to config file

    Returns:
        MonitorConfig instance
    """
    # Check explicit path
    if config_path:
        return _load_from_file(config_path)

    # Check environment variable
    env_path = os.environ.get("MONITOR_CONFIG")
    if env_path:
        return _load_from_file(env_path)

    # Check common locations
    search_paths = [
        Path.cwd() / "monitor.yaml",
        Path.cwd() / "monitor.yml",
        Path.cwd() / "monitor.json",
        Path.cwd() / "config" / "monitor.yaml",
        Path.cwd() / "config" / "monitor.yml",
        Path.cwd() / "config" / "monitor.json",
    ]

    # Add user config directory
    if os.name == "nt":  # Windows
        user_config = Path(os.environ.get("APPDATA", "")) / "monitor" / "config.yaml"
    else:  # Unix-like
        user_config = Path.home() / ".config" / "monitor" / "config.yaml"
    search_paths.append(user_config)

    for path in search_paths:
        if path.exists():
            return _load_from_file(str(path))

    # Return default config
    return MonitorConfig()


def _load_from_file(path: str) -> MonitorConfig:
    """Load configuration from a file."""
    path_obj = Path(path)

    if not path_obj.exists():
        raise FileNotFoundError(f"Config file not found: {path}")

    with open(path_obj, "r") as f:
        if path_obj.suffix in (".yaml", ".yml"):
            try:
                import yaml
                data = yaml.safe_load(f)
            except ImportError:
                raise ImportError("PyYAML required for YAML config files. Install with: pip install pyyaml")
        elif path_obj.suffix == ".json":
            data = json.load(f)
        else:
            raise ValueError(f"Unsupported config file format: {path_obj.suffix}")

    if data is None:
        return MonitorConfig()

    return MonitorConfig.from_dict(data)


def create_default_config_file(path: str) -> None:
    """Create a default configuration file at the given path."""
    config = MonitorConfig()
    path_obj = Path(path)
    path_obj.parent.mkdir(parents=True, exist_ok=True)

    with open(path_obj, "w") as f:
        if path_obj.suffix in (".yaml", ".yml"):
            try:
                import yaml
                yaml.dump(config.to_dict(), f, default_flow_style=False, sort_keys=False)
            except ImportError:
                raise ImportError("PyYAML required for YAML config files. Install with: pip install pyyaml")
        elif path_obj.suffix == ".json":
            json.dump(config.to_dict(), f, indent=2)
        else:
            raise ValueError(f"Unsupported config file format: {path_obj.suffix}")
