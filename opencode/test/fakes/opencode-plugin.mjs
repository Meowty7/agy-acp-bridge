export const Plugin = {
  define: (plugin) => plugin,
};

export const Provider = {
  ID: {
    make: (id) => String(id),
  },
  Info: {
    empty: (id) => ({ id: String(id), name: "", activation: "disabled" }),
  },
};

export const Model = {
  ID: {
    make: (id) => String(id),
  },
  Info: {
    default: (providerID, modelID) => ({
      providerID: String(providerID),
      id: String(modelID),
      modelID: String(modelID),
      capabilities: { input: [], output: [] },
      limit: { context: 0, output: 0 },
    }),
  },
};
