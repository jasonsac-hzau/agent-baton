import { findProjectById } from '../db/repository/project-repository.js';
import { queryFacts, type FactPage } from '../db/repository/fact-repository.js';
import { fail, ok, type Result } from '../domain/result.js';
import type { FactKind, FactScope, FactStatus } from '../shared/fact.js';
import { ERROR_CODES } from '../shared/codes.js';
import type { UseCaseContext } from './context.js';

export interface ListFactsInput {
  readonly projectId: string;
  readonly scope?: FactScope | undefined;
  readonly scopeRef?: string | undefined;
  readonly kind?: FactKind | undefined;
  readonly statuses?: readonly FactStatus[] | undefined;
  readonly query?: string | undefined;
  readonly limit?: number | undefined;
  readonly offset?: number | undefined;
}

const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 200;

export function listFacts(ctx: UseCaseContext, input: ListFactsInput): Result<FactPage> {
  const project = findProjectById(ctx.db, input.projectId);
  if (project === null) {
    return fail(ERROR_CODES.PROJECT_NOT_FOUND, '项目不存在', { projectId: input.projectId });
  }

  const limit = Math.min(Math.max(input.limit ?? DEFAULT_LIMIT, 1), MAX_LIMIT);
  const offset = Math.max(input.offset ?? 0, 0);

  const page = queryFacts(ctx.db, { ...input, limit, offset });
  return ok(page);
}
