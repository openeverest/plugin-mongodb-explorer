import type { WorkbenchQueryMode } from 'api/explorer.types';

export type QueryEditorMode = WorkbenchQueryMode | 'filter';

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

export function validateQuerySource(mode: QueryEditorMode, source: string): string | null {
  if (mode === 'mql') {
    const command = source.trim();
    if (!command) return 'Enter a MongoDB find or aggregate command.';
    if (
      !/^(?:db\s*\.\s*(?:[A-Za-z_$][\w$-]*|getCollection\s*\([^)]*\))\s*\.\s*)?(?:find|aggregate)\s*\(/.test(
        command
      )
    ) {
      return 'Start with find(...), aggregate(...), or db.collection.find(...)/aggregate(...).';
    }
    return null;
  }
  if (mode === 'filter') {
    let parsed: unknown;
    try {
      parsed = JSON.parse(source);
    } catch {
      return 'Filter is not valid JSON.';
    }
    if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') {
      return 'Filter must be a JSON object.';
    }
    return null;
  }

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
  }
  return null;
}

export function formatQuerySource(source: string): string {
  return JSON.stringify(JSON.parse(source), null, 2);
}

export function mongoOperatorCompletions(mode: QueryEditorMode, prefix: string): string[] {
  const operators =
    mode === 'find' || mode === 'filter'
      ? FIND_OPERATORS
      : mode === 'aggregate'
        ? AGGREGATE_OPERATORS
        : [...FIND_OPERATORS, ...AGGREGATE_OPERATORS, 'db', 'find', 'aggregate', 'getCollection', 'toArray'];
  const normalized = prefix.toLowerCase();
  return [...operators, ...EJSON_LITERALS].filter((operator) =>
    operator.toLowerCase().startsWith(normalized)
  );
}

export interface BrowseQueryFields {
  filter: string;
  projection: string;
  sort: string;
  limit: string;
}

export function buildBrowseQuery(fields: BrowseQueryFields): string {
  const filterError = validateQuerySource('filter', fields.filter);
  if (filterError) throw new Error(filterError);

  // The text is kept as typed: parsing it would round large integers.
  const command = [`"filter":${fields.filter.trim()}`];
  for (const [name, source] of [
    ['projection', fields.projection],
    ['sort', fields.sort],
  ] as const) {
    if (!source.trim()) continue;
    let value: unknown;
    try {
      value = JSON.parse(source);
    } catch {
      throw new Error(`${name} is not valid JSON.`);
    }
    if (!value || Array.isArray(value) || typeof value !== 'object') {
      throw new Error(`${name} must be a JSON object.`);
    }
    command.push(`"${name}":${source.trim()}`);
  }
  const limit = Number(fields.limit);
  if (!Number.isInteger(limit) || limit < 1 || limit > 1000) {
    throw new Error('Limit must be an integer between 1 and 1,000.');
  }
  command.push(`"limit":${limit}`);
  return `{${command.join(',')}}`;
}

// JavaScript rounds integers beyond 2^53, so write them as $numberLong before
// parsing. Strings are matched only to skip over them.
export function exactIntegers(source: string): string {
  return source.replace(/"(?:[^"\\]|\\.)*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g, (token) => {
    if (!/^-?\d+$/.test(token) || Number.isSafeInteger(Number(token))) return token;
    const fitsInt64 = BigInt.asIntN(64, BigInt(token)) === BigInt(token);
    return fitsInt64 ? `{"$numberLong":"${token}"}` : token;
  });
}

export function browseQueryFields(source: string): BrowseQueryFields {
  const command = JSON.parse(exactIntegers(source)) as Record<string, unknown>;
  return {
    filter: JSON.stringify(command.filter ?? {}, null, 2),
    projection: command.projection ? JSON.stringify(command.projection, null, 2) : '',
    sort: command.sort ? JSON.stringify(command.sort, null, 2) : '',
    limit: String(command.limit ?? 20),
  };
}
