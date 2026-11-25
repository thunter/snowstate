// One place to register Cytoscape extensions, shared by every graph view.
import cytoscape from "cytoscape";
import elk from "cytoscape-elk";

cytoscape.use(elk);

export default cytoscape;
