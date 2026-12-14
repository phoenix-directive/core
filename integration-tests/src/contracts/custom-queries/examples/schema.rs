use cosmwasm_schema::write_api;
use custom_queries::custom_query::CustomQueries;
use custom_queries::InstantiateMsg;

fn main() {
    write_api! {
        instantiate: InstantiateMsg,
        query: CustomQueries,
    }
}
