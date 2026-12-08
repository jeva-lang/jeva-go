#!/bin/sh
# Build jeva-demo for the corp server and install or update it.
# Usage: demo/deploy/deploy.sh            (from the jeva-go repository)
# The first run also installs the systemd unit and an empty /etc/jeva-demo.env;
# put the key there (sudo nano /etc/jeva-demo.env) and run it again.
set -eu

host=${JEVA_DEMO_HOST:-corp}
repo=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo"

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o dist/jeva-demo ./demo/cmd/jeva-demo
scp -q dist/jeva-demo demo/deploy/jeva-demo.service "$host":/tmp/
ssh "$host" 'set -eu
sudo install -d -m 755 /opt/jeva-demo
sudo install -m 755 /tmp/jeva-demo /opt/jeva-demo/jeva-demo
sudo install -m 644 /tmp/jeva-demo.service /etc/systemd/system/jeva-demo.service
rm -f /tmp/jeva-demo /tmp/jeva-demo.service
if [ ! -e /etc/jeva-demo.env ]; then
    printf "TYPESAFE_API_KEY=\n" | sudo tee /etc/jeva-demo.env >/dev/null
    sudo chmod 600 /etc/jeva-demo.env
    echo "created /etc/jeva-demo.env: put the key there"
fi
sudo systemctl daemon-reload
sudo systemctl enable --quiet jeva-demo
sudo systemctl restart jeva-demo
sleep 1
systemctl is-active jeva-demo
curl -fsS http://127.0.0.1:8081/api/demo/status; echo'
