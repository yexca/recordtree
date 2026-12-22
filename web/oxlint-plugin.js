// The rules of this project that Oxlint has no rule for. oxlint.config.ts enables them.

const COLOR = /#(?:[\da-f]{3,4}|[\da-f]{6}|[\da-f]{8})(?![\w-])|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/i;

/** Finds hex colors and color functions in strings. A name such as `red` passes, since Mantine has theme colors of that name. */
const noLiteralColor = {
  create(context) {
    const check = (node, text) => {
      const color = COLOR.exec(text)?.[0];
      if (!color) return;
      context.report({
        node,
        message: `Literal color \`${color}\`. Use a theme color of src/theme.ts or a \`--rt-*\` variable of src/styles.css, so that both color schemes work.`,
      });
    };
    return {
      Literal(node) {
        if (typeof node.value === 'string') check(node, node.value);
      },
      TemplateElement(node) {
        check(node, node.value.raw);
      },
    };
  },
};

/**
 * Requires every comment that disables a rule to name the rule and to give a reason. It cannot report a bare
 * `oxlint-disable` for the rest of a file, which disables this rule too.
 */
const explainSuppression = {
  create(context) {
    return {
      Program() {
        for (const { type, node, value, justification } of context.sourceCode.getDisableDirectives().directives) {
          if (type === 'enable' || (value && justification)) continue;
          context.report({
            node,
            message: `Name the rule and say why it does not apply here: \`oxlint-${type} <rule> -- <reason>\`.`,
          });
        }
      },
    };
  },
};

export default {
  meta: { name: 'recordtree' },
  rules: { 'no-literal-color': noLiteralColor, 'explain-suppression': explainSuppression },
};
