#!/bin/sh
# Compiles the sources and runs every *Test class in test/.
set -e
cd "$(dirname "$0")"
rm -rf out && mkdir -p out
javac -d out src/*.java test/*.java
for t in test/*Test.java; do
  java -cp out "$(basename "$t" .java)"
done
