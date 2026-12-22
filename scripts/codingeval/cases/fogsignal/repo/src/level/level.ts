export interface Reading {
  at: string
  metres: number
}

export const highest = (readings: Reading[]) => Math.max(...readings.map((r) => r.metres))
