import { Component, type ErrorInfo, type ReactNode } from 'react';
import { LoadErrorState } from './PageState';

interface PageErrorBoundaryProps {
  children: ReactNode;
}

interface PageErrorBoundaryState {
  failed: boolean;
  message: string;
}

/**
 * Catches a render error in one page and shows it with a Retry button, so the
 * console frame stays up instead of the whole app unmounting to a blank page
 * (#320). AppShell keys it by path, so moving to another page clears the error.
 */
export class PageErrorBoundary extends Component<PageErrorBoundaryProps, PageErrorBoundaryState> {
  state: PageErrorBoundaryState = { failed: false, message: '' };

  static getDerivedStateFromError(error: unknown): PageErrorBoundaryState {
    return { failed: true, message: error instanceof Error ? error.message : String(error) };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error('The page failed to render', error, info.componentStack);
  }

  render() {
    if (this.state.failed) {
      return (
        <LoadErrorState onRetry={() => this.setState({ failed: false, message: '' })}>
          This page failed to render: {this.state.message}
        </LoadErrorState>
      );
    }
    return this.props.children;
  }
}
