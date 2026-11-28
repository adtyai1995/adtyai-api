# Base UI Rules (This Project Uses `base-nova`, Not Radix)

This project's `web/components.json` is pinned to `style: "base-nova"` (`@base-ui/react`) with `rsc: false`. **Never use Radix-only APIs** (`asChild`, `SelectContent position="popper"`, `ToggleGroup type="single"`, `Accordion type="single" collapsible`, or single-thumb array `Slider defaultValue={[50]}`).

## Contents

- Composition: `render` prop (never `asChild`)
- Button / trigger as non-button element (`nativeButton={false}`)
- Select (`items` prop, placeholder, `alignItemWithTrigger`, multiple, object values)
- ToggleGroup (`multiple` boolean, array `defaultValue`)
- Slider (scalar vs range array)
- Accordion (`multiple` boolean, array `defaultValue`)

---

## Composition: `render` (Never `asChild`)

Base UI uses `render` to replace the default host element. Do not wrap triggers in extra elements and do not pass `asChild`.

**Incorrect:**

```tsx
<DialogTrigger asChild>
  <Button>Open</Button>
</DialogTrigger>
```

**Correct:**

```tsx
<DialogTrigger render={<Button />}>Open</DialogTrigger>
```

Applies to all trigger/close components: `DialogTrigger`, `SheetTrigger`, `AlertDialogTrigger`, `DropdownMenuTrigger`, `PopoverTrigger`, `TooltipTrigger`, `CollapsibleTrigger`, `DialogClose`, `SheetClose`, `NavigationMenuLink`, `BreadcrumbLink`, `SidebarMenuButton`, `Badge`, `Item`.

---

## Button / Trigger as Non-Button Element

When `render` swaps a button or trigger to a non-button element (`<a>`, `<span>`, `<InputGroupAddon>`), always pass `nativeButton={false}`.

**Incorrect:**

```tsx
<Button render={<a href="/docs" />}>Read the docs</Button>
```

**Correct:**

```tsx
<Button render={<a href="/docs" />} nativeButton={false}>
  Read the docs
</Button>

<PopoverTrigger render={<InputGroupAddon />} nativeButton={false}>
  Pick date
</PopoverTrigger>
```

---

## Select

Base UI requires an `items` prop on `<Select>` and uses a `{ value: null }` item for the placeholder. Positioning uses `alignItemWithTrigger`.

**Incorrect:**

```tsx
<Select>
  <SelectTrigger><SelectValue placeholder="Select a fruit" /></SelectTrigger>
</Select>
```

**Correct:**

```tsx
const items = [
  { label: "Select a fruit", value: null },
  { label: "Apple", value: "apple" },
  { label: "Banana", value: "banana" },
]

<Select items={items}>
  <SelectTrigger>
    <SelectValue />
  </SelectTrigger>
  <SelectContent alignItemWithTrigger={false} side="bottom">
    <SelectGroup>
      {items.map((item) => (
        <SelectItem key={String(item.value)} value={item.value}>{item.label}</SelectItem>
      ))}
    </SelectGroup>
  </SelectContent>
</Select>
```

### Multiple Selection & Object Values

```tsx
<Select items={items} multiple defaultValue={[]}>
  <SelectTrigger>
    <SelectValue>
      {(value: string[]) => value.length === 0 ? "Select fruits" : `${value.length} selected`}
    </SelectValue>
  </SelectTrigger>
  ...
</Select>

<Select defaultValue={plans[0]} itemToStringValue={(plan) => plan.name}>
  <SelectTrigger>
    <SelectValue>{(value) => value.name}</SelectValue>
  </SelectTrigger>
  ...
</Select>
```

---

## ToggleGroup

Base UI uses a `multiple` boolean prop (no `type` prop) and array `value` / `defaultValue`.

**Incorrect:**

```tsx
<ToggleGroup type="single" defaultValue="daily">
  <ToggleGroupItem value="daily">Daily</ToggleGroupItem>
</ToggleGroup>
```

**Correct:**

```tsx
// Single selection (defaultValue is still an array)
<ToggleGroup defaultValue={["daily"]} spacing={2}>
  <ToggleGroupItem value="daily">Daily</ToggleGroupItem>
  <ToggleGroupItem value="weekly">Weekly</ToggleGroupItem>
</ToggleGroup>

// Multi-selection
<ToggleGroup multiple>
  <ToggleGroupItem value="bold">Bold</ToggleGroupItem>
  <ToggleGroupItem value="italic">Italic</ToggleGroupItem>
</ToggleGroup>

// Controlled single value
const [value, setValue] = React.useState("normal")
<ToggleGroup value={[value]} onValueChange={(v) => setValue(v[0])}>
```

---

## Slider

Base UI accepts a plain number for a single thumb and an array for range sliders.

**Incorrect (single thumb):**

```tsx
<Slider defaultValue={[50]} max={100} step={1} />
```

**Correct:**

```tsx
// Single thumb
<Slider defaultValue={50} max={100} step={1} />

// Range slider
const [value, setValue] = React.useState([0.3, 0.7])
<Slider value={value} onValueChange={(v) => setValue(v as number[])} />
```

---

## Accordion

Base UI uses no `type` or `collapsible` prop, uses a `multiple` boolean prop, and always expects an array for `defaultValue`.

**Incorrect:**

```tsx
<Accordion type="single" collapsible defaultValue="item-1">
  <AccordionItem value="item-1">...</AccordionItem>
</Accordion>
```

**Correct:**

```tsx
<Accordion defaultValue={["item-1"]}>
  <AccordionItem value="item-1">...</AccordionItem>
</Accordion>

<Accordion multiple defaultValue={["item-1", "item-2"]}>
  <AccordionItem value="item-1">...</AccordionItem>
  <AccordionItem value="item-2">...</AccordionItem>
</Accordion>
```
