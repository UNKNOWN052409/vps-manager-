#!/usr/bin/env bash
set -euo pipefail
# run.sh — Start the ML Engine server
#
# Usage: bash ml-engine/run.sh
#   - Installs Python deps (first time only)
#   - Generates synthetic data if needed
#   - Trains models if needed
#   - Starts FastAPI inference server on 127.0.0.1:9010

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$SCRIPT_DIR"

echo "╔══════════════════════════════════════════╗"
echo "║       ML Engine — Startup               ║"
echo "╚══════════════════════════════════════════╝"

# Step 1: Install Python dependencies
if [ ! -d "venv" ]; then
    echo ""
    echo "📦 Creating Python virtual environment..."
    python -m venv venv
fi

source venv/bin/activate 2>/dev/null || source venv/Scripts/activate 2>/dev/null || true

# On Windows, activate differently
if [[ "$OSTYPE" == "msys" || "$OSTYPE" == "cygwin" ]]; then
    source venv/Scripts/activate 2>/dev/null || true
fi

echo ""
echo "📦 Installing Python dependencies..."
pip install -q -r requirements.txt 2>&1 | tail -3

# Step 2: Generate synthetic data
if [ ! -f "data/traffic.csv" ]; then
    echo ""
    echo "📊 Generating synthetic training data..."
    python train/synthetic_data.py
fi

# Step 3: Train models if needed
if [ ! -f "models/tft_traffic.onnx" ]; then
    echo ""
    echo "🧠 Training TFT Traffic Predictor..."
    python train/train_tft.py
fi

if [ ! -f "models/traffic_autoencoder.onnx" ]; then
    echo ""
    echo "🧠 Training Autoencoder (Anomaly Detection)..."
    python train/train_autoencoder.py
fi

if [ ! -f "models/waf_classifier.joblib" ]; then
    echo ""
    echo "🧠 Training WAF ML Classifier..."
    python train/train_waf.py
fi

if [ ! -f "models/resource_cpu.cbm" ]; then
    echo ""
    echo "🧠 Training CatBoost Resource Predictor..."
    python train/train_resource.py
fi

# Step 4: Start server
echo ""
echo "╔══════════════════════════════════════════╗"
echo "║  Starting ML Engine on 127.0.0.1:9010   ║"
echo "╚══════════════════════════════════════════╝"
echo ""

uvicorn serve.service:app \
    --host 127.0.0.1 \
    --port 9010 \
    --workers 1 \
    --log-level info
