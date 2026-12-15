#!/usr/bin/env node
import { existsSync, readdirSync, readFileSync, realpathSync } from 'node:fs'
import path from 'node:path'

const root = path.resolve(process.argv[2] || process.cwd())
const realRoot = realpathSync(root)
const markdownFiles = []
const excludedDirs = new Set([
  '.git',
  '.roadmap-sync',
  '.stackkit',
  '.stackkits-vm-workspace',
  'build',
  'coverage',
  'dist',
  'node_modules',
])
const excludedRelativeDirs = new Set([
  'scripts/public/templates',
])

function toRelativePath(fullPath) {
  return path.relative(root, fullPath).replaceAll(path.sep, '/')
}

function isExcludedDirectory(fullPath, name) {
  if (excludedDirs.has(name)) {
    return true
  }
  return excludedRelativeDirs.has(toRelativePath(fullPath))
}

function walk(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      if (isExcludedDirectory(fullPath, entry.name)) {
        continue
      }
      walk(fullPath)
    } else if (entry.isFile() && entry.name.endsWith('.md')) {
      markdownFiles.push(fullPath)
    }
  }
}

function isExternalLink(link) {
  return /^(https?:|mailto:|#)/i.test(link) || /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(link)
}

function isOutsideRoot(base, target) {
  const rel = path.relative(base, target)
  return rel === '..' || rel.startsWith('..' + path.sep) || path.isAbsolute(rel)
}

function resolveTarget(baseDir, target) {
  let decoded
  try {
    decoded = decodeURIComponent(target)
  } catch (error) {
    if (error instanceof URIError) return null
    throw error
  }
  if (decoded.startsWith('/')) {
    const websitePublicRoot = path.resolve(root, 'website/public')
    const websitePublicTarget = path.resolve(websitePublicRoot, decoded.slice(1))
    if (!isOutsideRoot(websitePublicRoot, websitePublicTarget) && existsSync(websitePublicTarget)) {
      return websitePublicTarget
    }
    return path.resolve(root, decoded.slice(1))
  }
  return path.resolve(baseDir, decoded)
}

// Optional file paths scope a consumer check without walking unrelated docs.
const selectedFiles = process.argv.slice(3)
if (selectedFiles.length > 0) {
  markdownFiles.push(...selectedFiles.map((file) => path.resolve(root, file)))
} else {
  walk(root)
}

const broken = []
const linkPattern = /\[[^\]]+\]\(([^)]+)\)/g

for (const file of markdownFiles) {
  const text = readFileSync(file, 'utf8')
  const baseDir = path.dirname(file)
  for (const match of text.matchAll(linkPattern)) {
    const raw = match[1].trim()
    if (!raw || raw.startsWith('<') || raw.startsWith('>') || isExternalLink(raw)) {
      continue
    }

    const target = raw.split('#')[0]
    if (!target) {
      continue
    }

    const fullTarget = resolveTarget(baseDir, target)
    if (
      !fullTarget ||
      isOutsideRoot(root, fullTarget) ||
      !existsSync(fullTarget) ||
      isOutsideRoot(realRoot, realpathSync(fullTarget))
    ) {
      broken.push({
        file: toRelativePath(file),
        link: raw,
      })
    }
  }
}

if (broken.length > 0) {
  console.error('Public markdown link check failed:')
  for (const item of broken) {
    console.error(`  ${item.file}: ${item.link}`)
  }
  process.exit(1)
}

console.log('Public markdown link check passed.')
