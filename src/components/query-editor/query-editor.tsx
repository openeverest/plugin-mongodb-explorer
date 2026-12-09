import { useEffect, useRef } from 'react';
import { autocompletion, type CompletionContext, type CompletionResult } from '@codemirror/autocomplete';
import { json, jsonParseLinter } from '@codemirror/lang-json';
import { linter, type Diagnostic } from '@codemirror/lint';
import { EditorState, Prec } from '@codemirror/state';
import { EditorView, keymap, placeholder } from '@codemirror/view';
import { basicSetup } from 'codemirror';
import { Box, Typography, useTheme } from '@mui/material';
import type { WorkbenchQueryMode } from 'api/explorer.types';
import { MONOSPACE_SX } from 'components/surface.constants';
import { mongoOperatorCompletions, validateQuerySource } from './query-editor.utils';

interface QueryEditorProps {
  label: string;
  mode: WorkbenchQueryMode;
  value: string;
  onChange: (value: string) => void;
  onRun: () => void;
}

const completionSource =
  (mode: WorkbenchQueryMode) =>
  (context: CompletionContext): CompletionResult | null => {
    const word = context.matchBefore(/\$[A-Za-z]*/);
    if (!word && !context.explicit) return null;
    const options = mongoOperatorCompletions(mode, word?.text ?? '').map((operator) => ({
      label: operator,
      type: 'keyword',
      detail: operator.startsWith('$') && operator.length > 1 ? 'MongoDB/EJSON' : undefined,
    }));
    return options.length === 0
      ? null
      : {
          from: word?.from ?? context.pos,
          options,
        };
  };

function workbenchDiagnostics(mode: WorkbenchQueryMode, view: EditorView): Diagnostic[] {
  const source = view.state.doc.toString();
  const message = validateQuerySource(mode, source);
  if (!message || message === 'Query is not valid JSON.') return [];
  return [
    {
      from: 0,
      to: Math.max(1, Math.min(source.length, 1)),
      severity: 'warning',
      message,
    },
  ];
}

export const QueryEditor = ({ label, mode, value, onChange, onRun }: QueryEditorProps) => {
  const theme = useTheme();
  const container = useRef<HTMLDivElement | null>(null);
  const editor = useRef<EditorView | null>(null);
  const valueRef = useRef(value);
  const onChangeRef = useRef(onChange);
  const onRunRef = useRef(onRun);

  valueRef.current = value;
  onChangeRef.current = onChange;
  onRunRef.current = onRun;

  useEffect(() => {
    if (!container.current) return;

    const state = EditorState.create({
      doc: valueRef.current,
      extensions: [
        basicSetup,
        json(),
        EditorView.lineWrapping,
        autocompletion({
          activateOnTyping: true,
          override: [completionSource(mode)],
        }),
        linter((view) => jsonParseLinter()(view).concat(workbenchDiagnostics(mode, view)), {
          delay: 250,
        }),
        Prec.highest(
          keymap.of([
            {
              key: 'Mod-Enter',
              run: () => {
                onRunRef.current();
                return true;
              },
            },
          ])
        ),
        placeholder(mode === 'find' ? '{\n  "filter": {}\n}' : '[\n  { "$match": {} }\n]'),
        EditorView.contentAttributes.of({
          'aria-label': label,
          'aria-multiline': 'true',
          role: 'textbox',
          spellcheck: 'false',
        }),
        EditorView.theme(
          {
            '&': {
              color: theme.palette.text.primary,
              backgroundColor: theme.palette.background.paper,
              fontSize: '0.8125rem',
            },
            '&.cm-focused': {
              outline: 'none',
            },
            '.cm-content': {
              fontFamily: 'monospace',
              padding: '12px 0',
              caretColor: theme.palette.primary.main,
            },
            '.cm-line': {
              paddingLeft: '12px',
            },
            '.cm-scroller': {
              minHeight: '230px',
              maxHeight: '420px',
              lineHeight: 1.55,
              fontFamily: 'monospace',
            },
            '.cm-gutters': {
              borderRight: `1px solid ${theme.palette.divider}`,
              backgroundColor:
                theme.palette.mode === 'dark' ? theme.palette.grey[900] : theme.palette.grey[50],
              color: theme.palette.text.disabled,
            },
            '.cm-activeLine, .cm-activeLineGutter': {
              backgroundColor: theme.palette.action.hover,
            },
            '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
              backgroundColor: `${theme.palette.primary.main}22`,
            },
            '.cm-cursor': {
              borderLeftColor: theme.palette.primary.main,
            },
            '.cm-tooltip': {
              borderColor: theme.palette.divider,
              backgroundColor: theme.palette.background.paper,
            },
          },
          { dark: theme.palette.mode === 'dark' }
        ),
        EditorView.updateListener.of((update) => {
          if (update.docChanged) onChangeRef.current(update.state.doc.toString());
        }),
      ],
    });

    const view = new EditorView({ state, parent: container.current });
    editor.current = view;
    return () => {
      view.destroy();
      editor.current = null;
    };
  }, [label, mode, theme]);

  useEffect(() => {
    const view = editor.current;
    if (view && view.state.doc.toString() !== value) {
      view.dispatch({
        changes: { from: 0, to: view.state.doc.length, insert: value },
      });
    }
  }, [value]);

  return (
    <Box>
      <Typography
        variant="caption"
        color="text.secondary"
        component="label"
        sx={{ display: 'block', px: 1.5, pt: 1.25, pb: 0.25, fontWeight: 600 }}
      >
        {label}
      </Typography>
      <Box
        ref={container}
        sx={{
          overflow: 'hidden',
          '& .cm-editor': { minHeight: 230 },
          '& .cm-content': MONOSPACE_SX,
          '& .cm-gutters': MONOSPACE_SX,
        }}
      />
    </Box>
  );
};
