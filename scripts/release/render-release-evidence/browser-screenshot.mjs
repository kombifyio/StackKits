import { readFile, stat } from 'node:fs/promises';
import path from 'node:path';
import {
  MIN_BROWSER_SCREENSHOT_HEIGHT,
  MIN_BROWSER_SCREENSHOT_WIDTH,
} from './constants.mjs';
import { resolveEvidenceRelativePath } from './browser-common.mjs';

export async function validateBrowserEvidenceScreenshot(root, screenshotPath) {
  const raw = String(screenshotPath || '').trim();
  if (!raw) return 'empty path';
  const resolved = resolveEvidenceRelativePath(root, raw);
  if (resolved.issue) return resolved.issue;
  const clean = resolved.clean;
  const ext = path.extname(clean).toLowerCase();
  if (!['.png', '.jpg', '.jpeg', '.webp'].includes(ext)) {
    return 'path must end with .png, .jpg, .jpeg, or .webp';
  }
  let info;
  try {
    info = await stat(resolved.path);
  } catch (error) {
    return `file missing (${error.code || error.message})`;
  }
  if (!info.isFile()) return 'not a file';
  if (info.size === 0) return 'empty file';
  const file = await readFile(resolved.path);
  if (!hasSupportedScreenshotSignature(file.subarray(0, 12))) {
    return 'not a PNG, JPEG, or WebP screenshot';
  }
  const structureIssue = validateScreenshotStructure(file);
  if (structureIssue) {
    return structureIssue;
  }
  const dimensions = screenshotDimensions(file);
  if (dimensions.issue) {
    return dimensions.issue;
  }
  if (dimensions.width < MIN_BROWSER_SCREENSHOT_WIDTH || dimensions.height < MIN_BROWSER_SCREENSHOT_HEIGHT) {
    return `dimensions = ${dimensions.width}x${dimensions.height}, want at least ${MIN_BROWSER_SCREENSHOT_WIDTH}x${MIN_BROWSER_SCREENSHOT_HEIGHT}`;
  }
  return '';
}

function hasSupportedScreenshotSignature(header) {
  if (header.length >= 8 && header.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) {
    return true;
  }
  if (header.length >= 3 && header[0] === 0xff && header[1] === 0xd8 && header[2] === 0xff) {
    return true;
  }
  return header.length >= 12 && header.subarray(0, 4).toString('ascii') === 'RIFF' && header.subarray(8, 12).toString('ascii') === 'WEBP';
}

function screenshotDimensions(buffer) {
  if (buffer.length >= 24 && buffer.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) {
    return {
      width: buffer.readUInt32BE(16),
      height: buffer.readUInt32BE(20),
    };
  }
  if (buffer.length >= 3 && buffer[0] === 0xff && buffer[1] === 0xd8 && buffer[2] === 0xff) {
    return jpegDimensions(buffer);
  }
  if (buffer.length >= 12 && buffer.subarray(0, 4).toString('ascii') === 'RIFF' && buffer.subarray(8, 12).toString('ascii') === 'WEBP') {
    return webpDimensions(buffer);
  }
  return { issue: 'cannot read screenshot dimensions' };
}

function validateScreenshotStructure(buffer) {
  if (buffer.length >= 8 && buffer.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) {
    return validatePNGStructure(buffer);
  }
  return '';
}

function validatePNGStructure(buffer) {
  let offset = 8;
  let sawIHDR = false;
  let sawIDAT = false;
  while (offset + 12 <= buffer.length) {
    const length = buffer.readUInt32BE(offset);
    const type = buffer.subarray(offset + 4, offset + 8).toString('ascii');
    const chunkEnd = offset + 12 + length;
    if (chunkEnd > buffer.length) {
      return `truncated PNG ${type || 'chunk'} chunk`;
    }
    if (!sawIHDR && type !== 'IHDR') {
      return 'PNG first chunk must be IHDR';
    }
    if (type === 'IHDR') {
      if (sawIHDR) return 'PNG contains duplicate IHDR chunk';
      if (length !== 13) return 'PNG IHDR chunk must be 13 bytes';
      sawIHDR = true;
    }
    if (type === 'IDAT') {
      sawIDAT = true;
    }
    if (type === 'IEND') {
      if (!sawIHDR) return 'PNG missing IHDR chunk';
      if (!sawIDAT) return 'PNG missing IDAT image data';
      if (chunkEnd !== buffer.length) return 'PNG contains trailing bytes after IEND';
      return '';
    }
    offset = chunkEnd;
  }
  if (!sawIHDR) return 'PNG missing IHDR chunk';
  if (!sawIDAT) return 'PNG missing IDAT image data';
  return 'PNG missing IEND chunk';
}

function jpegDimensions(buffer) {
  let offset = 2;
  while (offset < buffer.length) {
    while (offset < buffer.length && buffer[offset] !== 0xff) offset += 1;
    while (offset < buffer.length && buffer[offset] === 0xff) offset += 1;
    if (offset >= buffer.length) break;
    const marker = buffer[offset];
    offset += 1;
    if (marker === 0xd8 || marker === 0xd9) continue;
    if (offset + 2 > buffer.length) break;
    const length = buffer.readUInt16BE(offset);
    if (length < 2 || offset + length > buffer.length) break;
    if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) {
      if (length < 7) return { issue: 'short JPEG frame header' };
      return {
        height: buffer.readUInt16BE(offset + 3),
        width: buffer.readUInt16BE(offset + 5),
      };
    }
    offset += length;
  }
  return { issue: 'cannot read JPEG dimensions' };
}

function webpDimensions(buffer) {
  if (buffer.length < 16) return { issue: 'short WebP header' };
  const chunk = buffer.subarray(12, 16).toString('ascii');
  if (chunk === 'VP8X') {
    if (buffer.length < 30) return { issue: 'short VP8X header' };
    return {
      width: 1 + readUInt24LE(buffer, 24),
      height: 1 + readUInt24LE(buffer, 27),
    };
  }
  if (chunk === 'VP8L') {
    if (buffer.length < 25) return { issue: 'short VP8L header' };
    if (buffer[20] !== 0x2f) return { issue: 'invalid VP8L signature' };
    return {
      width: 1 + buffer[21] + ((buffer[22] & 0x3f) << 8),
      height: 1 + (buffer[22] >> 6) + (buffer[23] << 2) + ((buffer[24] & 0x0f) << 10),
    };
  }
  if (chunk === 'VP8 ') {
    if (buffer.length < 30) return { issue: 'short VP8 header' };
    if (buffer[23] !== 0x9d || buffer[24] !== 0x01 || buffer[25] !== 0x2a) {
      return { issue: 'invalid VP8 start code' };
    }
    return {
      width: buffer.readUInt16LE(26) & 0x3fff,
      height: buffer.readUInt16LE(28) & 0x3fff,
    };
  }
  return { issue: `unsupported WebP chunk ${chunk}` };
}

function readUInt24LE(buffer, offset) {
  return buffer[offset] | (buffer[offset + 1] << 8) | (buffer[offset + 2] << 16);
}
