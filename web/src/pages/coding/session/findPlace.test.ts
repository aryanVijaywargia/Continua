import { describe, expect, it } from 'vitest';
import { findInInput, findPlace } from './findPlace';

describe('findPlace', () => {
  it('finds the text as it is written', () => {
    expect(findPlace('Go (Test)', '(test')?.[0]).toBe('(Test');
    expect(findPlace('a', '')).toBeNull();
  });
});

describe('findInInput', () => {
  it('takes a quote of the text before one of the JSON', () => {
    const input = '{"command":"say \\"hi\\""}';
    expect(findInInput(input, '"')?.index).toBe(input.indexOf('\\"'));
    expect(findInInput(input, 'say "hi')?.[0]).toBe('say \\"hi');
    expect(findInInput('{"n":1}', '"n"')?.index).toBe(1);
  });

  it('takes a plain quote first in a text that is no JSON', () => {
    expect(findInInput('x " \\"', '"')?.index).toBe(2);
  });
});
