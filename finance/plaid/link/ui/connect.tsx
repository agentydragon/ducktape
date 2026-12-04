import { useEffect, useState } from "react";
import {
  Button,
  Checkbox,
  Combobox,
  Grid,
  Loader,
  NumberInput,
  Paper,
  SimpleGrid,
  Stack,
  Text,
  TextInput,
  Title,
  useCombobox,
} from "@mantine/core";
import { errorMessage, get } from "./api";
import type { components } from "./schema";

type Schema = components["schemas"];
type Institution = Schema["InstitutionProductsResponse"];
type Product = Schema["Product"];

interface ConnectProps {
  config: Schema["WebConfigResponse"];
  disabled: boolean;
  onConnect: (institution: Institution, label: string, request: Schema["LinkTokenRequest"]) => void;
}

export function ConnectInstitution({ config, disabled, onConnect }: ConnectProps) {
  const supportedProducts = config.products ?? [];
  const [query, setQuery] = useState("");
  const [institution, setInstitution] = useState<Institution | null>(null);
  const [options, setOptions] = useState<Schema["InstitutionSearchResult"][]>([]);
  const [label, setLabel] = useState("");
  const [products, setProducts] = useState<Product[]>(supportedProducts);
  const [days, setDays] = useState<string | number>(config.transaction_days);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const combobox = useCombobox({ onDropdownClose: () => combobox.resetSelectedOption() });
  const search = query.trim();
  const { institution_id: selectedId } = institution ?? {};

  useEffect(() => {
    if (selectedId || search.length < 2) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setLoading(true);
      void get<Schema["InstitutionSearchResult"][]>(
        `/api/institutions?q=${encodeURIComponent(search)}`,
        controller.signal
      )
        .then((results) => setOptions(results))
        .catch((error: unknown) => {
          if (!controller.signal.aborted) setError(errorMessage(error));
        })
        .finally(() => {
          if (!controller.signal.aborted) setLoading(false);
        });
    }, 200);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [search, selectedId]);

  async function selectInstitution(id: string) {
    combobox.closeDropdown();
    setInstitution(null);
    setLoading(true);
    setError("");
    try {
      const result = await get<Institution>(`/api/institutions/${encodeURIComponent(id)}`);
      setQuery(result.name);
      setInstitution(result);
      setProducts(result.syncable_products);
    } catch (error) {
      setError(errorMessage(error));
    } finally {
      setOptions([]);
      setLoading(false);
    }
  }

  const transactions = products.includes("transactions");
  const validDays =
    typeof days === "number" && Number.isInteger(days) && days >= 1 && days <= config.max_transaction_days;
  const canConnect =
    !disabled && !loading && institution !== null && products.length > 0 && (!transactions || validDays);

  return (
    <Paper withBorder p="md" component="section" aria-labelledby="connect-heading">
      <Stack gap="sm">
        <Title id="connect-heading" order={2} size="h3">
          Connect institution
        </Title>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            if (canConnect && institution) {
              onConnect(institution, label.trim(), {
                products,
                transaction_days_requested: transactions ? Number(days) : null,
              });
            }
          }}
        >
          <Stack gap="sm">
            <Grid align="end">
              <Grid.Col span={{ base: 12, sm: 4 }}>
                <Combobox store={combobox} onOptionSubmit={(id) => void selectInstitution(id)}>
                  <Combobox.Target>
                    <TextInput
                      label="Institution"
                      placeholder="Start typing a bank name"
                      value={query}
                      error={error || undefined}
                      disabled={disabled}
                      readOnly={loading && !combobox.dropdownOpened}
                      rightSection={loading && <Loader size="xs" />}
                      onFocus={() => {
                        if (search.length >= 2 && !institution) combobox.openDropdown();
                      }}
                      onBlur={() => combobox.closeDropdown()}
                      onChange={(event) => {
                        const value = event.currentTarget.value;
                        setQuery(value);
                        setInstitution(null);
                        setOptions([]);
                        setError("");
                        setLoading(false);
                        setProducts(supportedProducts);
                        if (value.trim().length >= 2) combobox.openDropdown();
                        else combobox.closeDropdown();
                        combobox.resetSelectedOption();
                      }}
                    />
                  </Combobox.Target>
                  <Combobox.Dropdown>
                    <Combobox.Options mah={240} style={{ overflowY: "auto" }}>
                      {options.map((option) => (
                        <Combobox.Option key={option.institution_id} value={option.institution_id}>
                          {option.name}
                        </Combobox.Option>
                      ))}
                      {!options.length && (
                        <Combobox.Empty>{loading ? "Searching…" : "No matching institutions"}</Combobox.Empty>
                      )}
                    </Combobox.Options>
                  </Combobox.Dropdown>
                </Combobox>
              </Grid.Col>
              <Grid.Col span={{ base: 12, sm: transactions ? 3 : 5 }}>
                <TextInput
                  label="Label (optional)"
                  value={label}
                  onChange={(event) => setLabel(event.currentTarget.value)}
                  disabled={disabled}
                />
              </Grid.Col>
              {transactions && (
                <Grid.Col span={{ base: 12, sm: 2 }}>
                  <NumberInput
                    label="History days"
                    value={days}
                    onChange={setDays}
                    min={1}
                    max={config.max_transaction_days}
                    allowDecimal={false}
                    disabled={disabled}
                  />
                </Grid.Col>
              )}
              <Grid.Col span={{ base: 12, sm: 3 }}>
                <Button type="submit" fullWidth disabled={!canConnect}>
                  Connect
                </Button>
              </Grid.Col>
            </Grid>
            <Checkbox.Group
              label="Products"
              value={products}
              onChange={(selected) => setProducts(supportedProducts.filter((product) => selected.includes(product)))}
            >
              <SimpleGrid cols={{ base: 1, xs: 3 }} mt="xs" spacing="xs">
                {supportedProducts.map((product) => (
                  <Checkbox
                    key={product}
                    value={product}
                    label={product}
                    disabled={disabled || Boolean(institution && !institution.syncable_products.includes(product))}
                  />
                ))}
              </SimpleGrid>
            </Checkbox.Group>
            {institution &&
              (institution.syncable_products.length === 0 || institution.unsupported_products.length > 0) && (
                <Text size="sm" c="dimmed">
                  {institution.syncable_products.length === 0
                    ? `${institution.name} offers no Plaid product this app knows how to sync.`
                    : `Additional products offered by ${institution.name}: ${institution.unsupported_products.join(", ")}. This app does not request them.`}
                </Text>
              )}
          </Stack>
        </form>
      </Stack>
    </Paper>
  );
}
