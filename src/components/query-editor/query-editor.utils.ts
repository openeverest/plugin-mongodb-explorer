import type { WorkbenchQueryMode } from 'api/explorer.types';

const FIND_OPERATORS = [
  '$eq',
  '$ne',
  '$gt',
  '$gte',
  '$lt',
  '$lte',
  '$in',
  '$nin',
  '$exists',
  '$type',
  '$expr',
  '$regex',
  '$options',
  '$all',
  '$elemMatch',
  '$size',
  '$and',
  '$or',
  '$nor',
  '$not',
];

const AGGREGATE_OPERATORS = [
  '$match',
  '$project',
  '$group',
  '$sort',
  '$limit',
  '$skip',
  '$unwind',
  '$lookup',
  '$count',
  '$facet',
  '$addFields',
  '$set',
  '$unset',
  '$replaceRoot',
  '$replaceWith',
  '$sample',
  '$mergeObjects',
  '$sum',
  '$avg',
  '$min',
  '$max',
  '$push',
  '$addToSet',
  '$map',
  '$filter',
  '$reduce',
  '$concat',
  '$ifNull',
  '$cond',
  '$dateToString',
  '$toObjectId',
];

const EJSON_LITERALS = [
  '$oid',
  '$date',
  '$numberLong',
  '$numberDecimal',
  '$numberDouble',
  '$binary',
  '$regularExpression',
  '$timestamp',
  '$minKey',
  '$maxKey',
];

const findFields = new Set(['filter', 'projection', 'sort', 'limit']);

export function validateQuerySource(mode: WorkbenchQueryMode, source: string): string | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(source);
  } catch {
    return 'Query is not valid JSON.';
  }

  if (mode === 'find') {
    if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') {
      return 'A find query must be a JSON object.';
    }
    const command = parsed as Record<string, unknown>;
    const unsupported = Object.keys(command).find((field) => !findFields.has(field));
    if (unsupported) {
      return `Find queries do not support "${unsupported}".`;
    }
    for (const field of ['filter', 'projection', 'sort']) {
      const value = command[field];
      if (value !== undefined && (!value || Array.isArray(value) || typeof value !== 'object')) {
        return `${field} must be a JSON object.`;
      }
    }
    if (
      command.limit !== undefined &&
      (!Number.isInteger(command.limit) || (command.limit as number) < 1 || (command.limit as number) > 1000)
    ) {
      return 'limit must be an integer between 1 and 1,000.';
    }
    return null;
  }

  if (!Array.isArray(parsed)) {
    return 'An aggregation pipeline must be a JSON array.';
  }
  if (parsed.length === 0) {
    return 'An aggregation pipeline must contain at least one stage.';
  }
  if (parsed.length > 100) {
    return 'An aggregation pipeline cannot contain more than 100 stages.';
  }

  for (const [index, stage] of parsed.entries()) {
    if (!stage || Array.isArray(stage) || typeof stage !== 'object') {
      return `Pipeline stage ${index + 1} must be a JSON object.`;
    }
    const operators = Object.keys(stage);
    if (operators.length !== 1) {
      return `Pipeline stage ${index + 1} must contain exactly one operator.`;
    }
    const operator = operators[0];
    if (operator === '$out' || operator === '$merge') {
      return `${operator} is disabled in the read-only workbench.`;
    }
    if (
      operator === '$limit' &&
      (!Number.isInteger(stage[operator]) || stage[operator] < 1 || stage[operator] > 1000)
    ) {
      return '$limit must be an integer between 1 and 1,000.';
    }
  }
  return null;
}

export function formatQuerySource(source: string): string {
  return JSON.stringify(JSON.parse(source), null, 2);
}

export function mongoOperatorCompletions(mode: WorkbenchQueryMode, prefix: string): string[] {
  const operators = mode === 'find' ? FIND_OPERATORS : AGGREGATE_OPERATORS;
  const normalized = prefix.toLowerCase();
  return [...operators, ...EJSON_LITERALS].filter((operator) =>
    operator.toLowerCase().startsWith(normalized)
  );
}
