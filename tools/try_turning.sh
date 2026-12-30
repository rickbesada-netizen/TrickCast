adb shell settings put global hide_error_dialogs 1
bad=0
for i in 1 2 3; do
  adb logcat -c
  ./gradlew --no-daemon connectedDebugAndroidTest -Pandroid.testInstrumentationRunnerArguments.class=app.trickcast.MirrorTest#fillsTheTv > out.txt 2>&1 && echo "TURN round $i passed" || { echo "TURN round $i FAILED"; grep -E 'Error|FAILED' out.txt | head -5; bad=1; }
  adb logcat -d | grep -E 'TrickCast *: .*(trimmer|look)' | cut -c7-150 | sed "s/^/LOG$i /"
done
adb pull /sdcard/shots shots > /dev/null; for f in shots/6-filled-*.png; do echo "SHOT $(basename $f) $(convert $f -resize 400x -quality 60 jpg:- | base64 -w0)"; done
exit $bad
