import { defineConfig } from "blume";

const repository = "https://github.com/Aniket-508/openui-go";
const reference = "https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang";

export default defineConfig({
  title: "OpenUI for Go",
  description: "Parse, stream, run, check and prompt OpenUI Lang in pure Go.",
  content: { root: "content" },
  deployment: { site: "https://openui-go.vercel.app" },
  logo: {
    image: { light: "/openui-logo-wordmark.svg", alt: "OpenUI" },
    text: "for Go",
  },
  navigation: {
    actions: [{ label: "GitHub", href: repository }],
    cta: { label: "API reference", href: reference },
    sidebar: [
      { label: "Get started", items: ["/", "/quickstart"] },
      {
        label: "Go integration",
        items: ["/streaming", "/runtime", "/editing", "/checking", "/system-prompt", "/library-spec"],
      },
      { label: "Reference", items: ["/spec-coverage", "/limits", "/api"] },
    ],
  },
  footer: {
    links: [
      { label: "pkg.go.dev", href: reference },
      { label: "openui-mygo", href: "https://openui-mygo.vercel.app" },
      { label: "OpenUI", href: "https://www.openui.com/" },
    ],
    socials: { github: repository },
  },
  theme: {
    mode: "light",
    toggle: false,
    background: "#ffffff",
    accent: "#18181b",
    radius: "md",
    fonts: { display: "inter", body: "inter", mono: "jetbrains-mono" },
  },
  markdown: { imageZoom: true, code: { wrap: true, icons: false } },
});
