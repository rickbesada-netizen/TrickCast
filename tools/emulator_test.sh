#!/usr/bin/env bash
# Runs the phone tests against a simulated AirPlay TV on this computer.
set -uo pipefail
/tmp/receiver -listen 0.0.0.0:7000 -profile modern -auth pin -code 1234 -decode=false -name "Test TV" > receiver.log 2>&1 &
tv=$!
adb logcat -c
./gradlew --no-daemon connectedDebugAndroidTest -Pandroid.injected.androidTest.leaveApksInstalledAfterRun=true
result=$?
adb logcat -d > logcat.txt
adb pull /sdcard/shots screenshots || true
# Small copies in the log, so the run can be looked at without downloading anything.
for shot in $(find screenshots -name '*.png' | sort); do
  echo "SHOT $(basename "$shot") $(convert "$shot" -resize 400x -quality 60 jpg:- | base64 -w0)"
done
grep -E 'GoLog|AudioRecord|AudioPolicy|AudioFlinger|app.trickcast' logcat.txt | grep -iE 'GoLog|error|record|capture|denied|sound|permission' | grep -viE 'UiAuto|TestRunner|installd' | tail -70
kill -INT $tv; wait $tv
grep "final stats" receiver.log
grep -Eq 'video_decrypted=[1-9][0-9]+ ' receiver.log || { echo "no video reached the TV"; exit 1; }
grep -q 'video_crypto_errors=0' receiver.log || { echo "the TV could not decrypt the video"; exit 1; }
exit $result
