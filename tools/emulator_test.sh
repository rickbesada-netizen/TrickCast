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
# Has the phone update itself to a newer build, by pressing what a person would.
if [ $result = 0 ]; then
  installed() { adb shell dumpsys package app.trickcast | grep -oE 'versionCode=[0-9]+' | head -1; }
  (cd /tmp/updates && python3 -m http.server 8998 > /dev/null 2>&1) & page=$!
  adb shell appops set app.trickcast REQUEST_INSTALL_PACKAGES allow
  adb shell am force-stop app.trickcast
  before=$(installed); echo "before the update: $before"
  adb shell monkey -p app.trickcast -c android.intent.category.LAUNCHER 1 > /dev/null 2>&1
  result=1
  for try in $(seq 40); do
    sleep 2
    now=$(installed); [ -n "$now" ] && [ "$now" != "$before" ] && { echo "after the update: $now"; result=0; break; }
    adb shell uiautomator dump /sdcard/ui.xml > /dev/null 2>&1
    spot=$(adb shell cat /sdcard/ui.xml | python3 -c "
import re, sys
for node in re.findall(r'<node [^>]*>', sys.stdin.read()):
    if re.search(r'text=\"Update\"', node, re.I):
        a, b, c, d = map(int, re.search(r'bounds=\"\[(\d+),(\d+)\]\[(\d+),(\d+)\]', node).groups()); print((a + c) // 2, (b + d) // 2); break")
    [ -n "$spot" ] && { [ -f shot9 ] || { touch shot9; adb exec-out screencap -p > 9-update.png; }; adb shell input tap $spot; }
  done
  [ $result = 0 ] || { echo "the phone did not update itself"; adb exec-out screencap -p > 9-stuck.png; }
  if [ $result = 0 ]; then # the owner ends TrickCast, and brings it back
    says() { adb shell am force-stop app.trickcast; adb shell monkey -p app.trickcast -c android.intent.category.LAUNCHER 1 > /dev/null 2>&1
      for try in $(seq 15); do sleep 2; adb shell uiautomator dump /sdcard/ui.xml > /dev/null 2>&1; adb shell cat /sdcard/ui.xml | grep -q "$1" && return 0; done; echo "the phone does not say: $1"; return 1; }
    echo '{"state":"ended","message":"Bye for now","link":"https://example.com"}' > /tmp/updates/status.json
    says "Bye for now" && adb exec-out screencap -p > 9-ended.png || result=1
    echo '{"state":"live","message":"","link":""}' > /tmp/updates/status.json
    says "Screens nearby" || result=1
  fi
  kill $page
fi
adb logcat -d > logcat.txt
adb pull /sdcard/shots screenshots || true
mv 9-*.png screenshots/ 2>/dev/null
# Small copies in the log, so the run can be looked at without downloading anything.
for shot in $(find screenshots -name '*.png' | sort); do
  echo "SHOT $(basename "$shot") $(convert "$shot" -resize 400x -quality 60 jpg:- | base64 -w0)"
done
echo "--- filling the TV"; grep -E "TrickCast *: .*(trimmer|look)" logcat.txt | cut -c1-200 | tail -150
echo "--- the TV's counts"; grep -oE 'setup=[0-9]+|video_decrypted=[0-9]+|audio=[0-9]+' receiver.log | paste - - - | uniq
echo "--- the phone's log"; grep -E 'GoLog|TrickCast' logcat.txt | grep -E '\[AUDIO|sound|session ended|TrickCast|AUDIO\]|STREAM' | grep -vE 'AUDIO-SYNC|AUDIO-CAPTURE' | cut -c1-260 | tail -170
kill $google; echo "--- the Google TV"; tail -40 remote-tv.log
kill -INT $tv; wait $tv
grep "final stats" receiver.log
grep -Eq 'video_decrypted=[1-9][0-9]+ ' receiver.log || { echo "no video reached the TV"; exit 1; }
grep -q 'video_crypto_errors=0' receiver.log || { echo "the TV could not decrypt the video"; exit 1; }
exit $result
