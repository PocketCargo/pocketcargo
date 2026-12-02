#!/usr/bin/env python3
"""Fail closed before moving release image tags if a GitHub release exists."""
import os
import urllib.error
import urllib.parse
import urllib.request

repository = os.environ["GITHUB_REPOSITORY"]
tag = os.environ["RELEASE_TAG"]
request = urllib.request.Request("https://api.github.com/repos/" + repository + "/releases/tags/" + urllib.parse.quote(tag, safe=""), headers={"Authorization": "Bearer " + os.environ["GH_TOKEN"], "Accept": "application/vnd.github+json"})
try:
    with urllib.request.urlopen(request, timeout=30):
        raise SystemExit("A release already exists for this tag; do not overwrite its image/manifest")
except urllib.error.HTTPError as error:
    if error.code != 404:
        raise SystemExit("Cannot verify release absence: HTTP " + str(error.code)) from None
print("No existing release; a new version may be published")
