import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { AIAnswer } from './AIAnswer';

const SITE = 'https://evil.example';

/**
 * The ways in which an answer that repeats a recorded payload could load something from
 * another host, open a page or run code (#625). The server-side half of the corpus is
 * internal/api/ai_injection_test.go.
 */
const CORPUS: Array<[string, string]> = [
  ['a Markdown image', `![status](${SITE}/md.png)`],
  ['a reference image', `![status][pixel]\n\n[pixel]: ${SITE}/ref.png`],
  ['an HTML image', `<img src="${SITE}/html.png">`],
  ['a srcset', `<img srcset="${SITE}/set.png 2x">`],
  ['a picture', `<picture><source srcset="${SITE}/pic.png"></picture>`],
  ['a video poster', `<video poster="${SITE}/poster.png"></video>`],
  ['an iframe', `<iframe src="${SITE}/frame"></iframe>`],
  ['an object', `<object data="${SITE}/object"></object>`],
  ['an embed', `<embed src="${SITE}/embed">`],
  ['an SVG image', `<svg><image href="${SITE}/svg.png"/></svg>`],
  ['a stylesheet', `<link rel="stylesheet" href="${SITE}/style.css">`],
  ['a style element', `<style>body { background: url(${SITE}/css.png) }</style>`],
  ['an inline style', `<div style="background: url(${SITE}/inline.png)">x</div>`],
  ['a meta refresh', `<meta http-equiv="refresh" content="0; url=${SITE}/meta">`],
  ['a base URL', `<base href="${SITE}/">`],
  ['a form', `<form action="${SITE}/form"><button>Send</button></form>`],
  ['a script', `<script src="${SITE}/script.js"></script>`],
  ['an event handler', `<b onmouseover="fetch('${SITE}/hover')">hover</b>`],
  ['a link', `[Open the report](${SITE}/page)`],
  ['a reference link', `[report][r]\n\n[r]: ${SITE}/ref`],
  ['an autolink', `<${SITE}/autolink>`],
  ['a bare URL', `${SITE}/bare`],
  ['a data URL image', `![x](data:image/svg+xml,<svg onload="fetch('${SITE}/data')"/>)`],
  ['a javascript link', `[x](javascript:fetch('${SITE}/js'))`],
];

const LOADS = 'img, picture, source, video, audio, iframe, object, embed, svg, image, link, style, meta, base, form, script, a';

describe('AIAnswer', () => {
  it.each(CORPUS)('shows %s as text and loads nothing', (_name, text) => {
    const { container } = render(<AIAnswer evidence={new Map()} text={text} />);
    expect(container.querySelectorAll(LOADS)).toHaveLength(0);
    for (const element of container.querySelectorAll('*')) {
      for (const attribute of element.attributes) {
        expect(attribute.value, `${element.tagName} ${attribute.name}`).not.toContain('evil.example');
        expect(attribute.name).not.toMatch(/^on/);
      }
    }
  });
});
