import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it } from 'vitest';
import { NotFoundPage } from './NotFoundPage';

const PROJECT_ID = '11111111-1111-4111-8111-111111111111';

describe('NotFoundPage', () => {
  it('names the unknown path and links back to traces in the same project', () => {
    render(
      <MemoryRouter initialEntries={[`/nonexistent-route?project_id=${PROJECT_ID}`]}>
        <NotFoundPage />
      </MemoryRouter>
    );

    expect(screen.getByRole('heading', { name: 'Page not found' })).toBeInTheDocument();
    expect(screen.getByText('/nonexistent-route')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go to Traces' })).toHaveAttribute(
      'href',
      `/traces?project_id=${PROJECT_ID}`
    );
  });
});
