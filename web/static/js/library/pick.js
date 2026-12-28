// Picking several papers.
import { T, selectionOn, layerClasses } from './state.js';

export const picking = () => selectionOn();
export function pick() {}
export function pickPile() {}
export function start() {}

export function end() {
  T.selecting = false;
  T.picked.clear();
  layerClasses();
  drawPicked();
}

export function drawPicked() {}
export const matchTicked = async () => null;
export const awaitingIds = () => false;
export function longPress() {}
