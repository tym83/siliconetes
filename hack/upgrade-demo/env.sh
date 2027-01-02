# Shared settings of the upgrade demo: a second emulated chip, separate from the silicon stand chip.
CHIP_PORT=${CHIP_PORT:-2389}
CHIP_DBG=${CHIP_DBG:-8090}
JDIR=${JDIR:-/var/lib/siliconetes/upgrade}
FROM=${FROM:-v1.37.0}
TO=${TO:-v1.38.0}
start_chip() {  # start_chip <log>: powers on the upgrade chip on $JDIR/nvm.journal
  setsid nohup bin/siliconetes --listen 0.0.0.0:$CHIP_PORT --debug-listen 0.0.0.0:$CHIP_DBG \
    --journal $JDIR/nvm.journal > "$1" 2>&1 < /dev/null &
  echo $! > $JDIR/chip.pid
  sleep 3
}
stop_chip() { [ -f $JDIR/chip.pid ] && kill "$(cat $JDIR/chip.pid)" 2>/dev/null; sleep 2; }
