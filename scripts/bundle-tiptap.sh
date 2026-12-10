#!/usr/bin/env bash
# One-time build script to bundle Tiptap + ProseMirror dependencies
# into a single vendored JS file. Run when Tiptap extensions change.
#
# Usage: ./scripts/bundle-tiptap.sh
# Requires: node, npm

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
WEBMAIL_DIR="$(dirname "$SCRIPT_DIR")"
BUILD_DIR="$WEBMAIL_DIR/.tiptap-build"
OUTPUT="$WEBMAIL_DIR/static/js/tiptap-bundle.js"

echo "Building Tiptap bundle..."

rm -rf "$BUILD_DIR"
mkdir -p "$BUILD_DIR"
cd "$BUILD_DIR"

cat > package.json << 'PKGJSON'
{
  "private": true,
  "type": "module",
  "dependencies": {
    "@tiptap/core": "^2.10.0",
    "@tiptap/starter-kit": "^2.10.0",
    "@tiptap/extension-link": "^2.10.0",
    "@tiptap/extension-placeholder": "^2.10.0",
    "@tiptap/extension-image": "^2.10.0",
    "@tiptap/extension-table": "^2.10.0",
    "@tiptap/extension-table-row": "^2.10.0",
    "@tiptap/extension-table-cell": "^2.10.0",
    "@tiptap/extension-table-header": "^2.10.0",
    "esbuild": "^0.24.0"
  }
}
PKGJSON

cat > entry.js << 'ENTRY'
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import Link from '@tiptap/extension-link';
import Placeholder from '@tiptap/extension-placeholder';
import Image from '@tiptap/extension-image';
import Table from '@tiptap/extension-table';
import TableRow from '@tiptap/extension-table-row';
import TableCell from '@tiptap/extension-table-cell';
import TableHeader from '@tiptap/extension-table-header';

window.TiptapEditor = Editor;
window.TiptapExtensions = {
  StarterKit,
  Link,
  Placeholder,
  Image,
  Table,
  TableRow,
  TableCell,
  TableHeader,
};
ENTRY

npm install --silent 2>/dev/null
npx esbuild entry.js --bundle --minify --format=iife --outfile="$OUTPUT"

rm -rf "$BUILD_DIR"

echo "Bundle written to: $OUTPUT"
ls -lh "$OUTPUT"
