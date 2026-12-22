import { Routes } from 'react-router-dom';
import { codingRoutes } from './codingRoutes';

/** The whole section in one file of its own, so that the traces load without it and it without them. */
export function CodingSection() {
  return <Routes>{codingRoutes}</Routes>;
}
