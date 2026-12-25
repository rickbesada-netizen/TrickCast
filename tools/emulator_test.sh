#!/usr/bin/env bash
# Runs the phone tests against a simulated AirPlay TV and a simulated Google TV on this computer.
set -uo pipefail
/tmp/receiver -listen 0.0.0.0:7000 -profile modern -auth pin -code 1234 -decode=false -name "Test TV" -stats-interval 2s > receiver.log 2>&1 &
tv=$!
python3 tools/test_tv.py --android-only > remote-tv.log 2>&1 &
google=$!
adb shell settings put global hide_error_dialogs 1
adb logcat -c
./gradlew --no-daemon connectedDebugAndroidTest -Pandroid.injected.androidTest.leaveApksInstalledAfterRun=true
result=$?
adb logcat -d > logcat.txt
adb pull /sdcard/shots screenshots || true
# Small copies in the log, so the run can be looked at without downloading anything.
for shot in $(find screenshots -name '*.png' | sort); do
  echo "SHOT $(basename "$shot") $(convert "$shot" -resize 400x -quality 60 jpg:- | base64 -w0)"
done
echo "--- the TV's counts"; grep -oE 'setup=[0-9]+|video_decrypted=[0-9]+|audio=[0-9]+' receiver.log | paste - - - | uniq
echo "--- the phone's log"; grep -E 'GoLog|TrickCast' logcat.txt | grep -E '\[AUDIO|sound|session ended|TrickCast|AUDIO\]|STREAM' | grep -vE 'AUDIO-SYNC|AUDIO-CAPTURE' | cut -c1-260 | tail -170
kill $google; echo "--- the Google TV"; tail -40 remote-tv.log
kill -INT $tv; wait $tv
grep "final stats" receiver.log
grep -Eq 'video_decrypted=[1-9][0-9]+ ' receiver.log || { echo "no video reached the TV"; exit 1; }
grep -q 'video_crypto_errors=0' receiver.log || { echo "the TV could not decrypt the video"; exit 1; }
exit $result
