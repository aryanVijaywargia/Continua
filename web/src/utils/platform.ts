/** The label of a shortcut that takes Cmd on an Apple device and Ctrl elsewhere. */
export function shortcutLabel(key: string): string {
  return /(mac|iphone|ipad)/i.test(navigator.platform) ? `⌘${key}` : `Ctrl+${key}`;
}
