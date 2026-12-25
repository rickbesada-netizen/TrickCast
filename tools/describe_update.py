"""Writes update-PLATFORM.json, by which installed TrickCasts learn of a new build.
Usage: describe_update.py PLATFORM FILE FOLDER [BUILD]"""
import hashlib, json, os, sys

platform, path, folder = sys.argv[1:4]
build = int(sys.argv[4] if len(sys.argv) > 4 else os.environ["GITHUB_RUN_NUMBER"])
data = open(path, "rb").read()
with open(os.path.join(folder, f"update-{platform}.json"), "w") as out:
    json.dump({"build": build, "version": f"1.0.{build}", "file": os.path.basename(path), "size": len(data), "sha256": hashlib.sha256(data).hexdigest()}, out)
